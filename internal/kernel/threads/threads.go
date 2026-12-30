// Package threads reads one thread, its messages and what they say. internal/kernel/intake writes them.
//
// Its errors never have anything of a message in them, so they can be logged.
package threads

import (
	"context"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/files"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	pageSize  = 50
	maxBodies = 5
)

// ErrNotFound is the error for a thread, a message or a version that isn't there.
var ErrNotFound = errors.New("there is no such thing")

// Thread is a thread with its newest messages.
type Thread struct {
	lists.Thread
	Messages []Message // the newest first
	More     bool      // it has older ones
}

// Message is what its row says of a message.
type Message struct {
	ID, Type                  string
	Direction                 contract.Direction
	SortAt                    time.Time
	Title                     string
	Participants              []contract.Participant // the first of them, without their domains
	ParticipantCount          int64
	DeliveredTo               []string // the first of them
	Read                      bool
	SenderVerified            contract.Verified
	Suspect, Truncated, Lossy bool
	Files                     []File // the first of them
	FileCount                 int64
	content                   File
}

// Version is which version of its content the message has. It is the hash of the file.
func (m Message) Version() string { return m.content.hash }

// File is one of a message's files. The name and the charset can be missing.
type File struct {
	ID, Role, Name     string
	MediaType, Charset string
	Size               int64
	hash               string
}

// shown are the parts of a message's row that Message needs.
var shown = []string{
	rows.PK, "type", "thread", "direction", "sortAt", "title", "participants", "participantCount", "deliveredTo", "read",
	"senderVerified", "variables", "hints", "files", "fileCount", "content",
}

// Read reads a thread and its newest messages. It fails with ErrNotFound if there is no such thread.
func Read(ctx context.Context, client *dynamodb.Client, table, account, thread string) (Thread, error) {
	reply, err := client.Query(ctx, &dynamodb.QueryInput{
		TableName:                 &table,
		KeyConditionExpression:    aws.String(rows.PK + " = :pk"),
		ExpressionAttributeValues: rows.Item{":pk": rows.Text(rows.ThreadPartition(account, thread))},
		// Backwards, so the thread's own row comes first, as META is after every M#, and then the newest messages.
		ScanIndexForward: aws.Bool(false),
		ConsistentRead:   aws.Bool(true),
		Limit:            aws.Int32(1 + pageSize + 1), // one more, to know whether there are more
	})
	if err != nil {
		return Thread{}, fmt.Errorf("read a thread: %w", err)
	}
	if len(reply.Items) == 0 || text(reply.Items[0][rows.SK]) != text(rows.ThreadKey(account, thread)[rows.SK]) {
		return Thread{}, ErrNotFound
	}
	shownThread, err := lists.Show(account, reply.Items[0])
	if err != nil {
		return Thread{}, err
	}
	members := reply.Items[1:]
	read := Thread{Thread: shownThread, More: len(members) > pageSize}
	members = members[:min(len(members), pageSize)]

	ids, keys := make([]string, len(members)), make([]rows.Item, len(members))
	for i, member := range members {
		sort := text(member[rows.SK]) // M#<time>#<message>
		ids[i] = sort[strings.LastIndex(sort, "#")+1:]
		keys[i] = rows.MessageKey(account, ids[i])
	}
	found, err := rows.ReadBatch(ctx, client, table, keys, shown)
	if err != nil {
		return Thread{}, fmt.Errorf("a thread's messages: %w", err)
	}
	byPartition := make(map[string]rows.Item, len(found))
	for _, row := range found {
		byPartition[text(row[rows.PK])] = row
	}
	for _, id := range ids {
		row := byPartition[rows.MessagePartition(account, id)]
		if text(row["thread"]) != thread { // it has gone since the query, or is in another thread now
			continue
		}
		message, err := show(id, row)
		if err != nil {
			return Thread{}, err
		}
		read.Messages = append(read.Messages, message)
	}
	return read, nil
}

// Opened is which messages of a thread a client needs the bodies of when somebody opens it: the latest, and then the
// newest that are unread. It gives their places in the list, in that order.
func Opened(messages []Message) []int {
	var opened []int
	for i, m := range messages {
		if (i == 0 || !m.Read) && len(opened) < maxBodies {
			opened = append(opened, i)
		}
	}
	return opened
}

// ReadMessage reads one message. It fails with ErrNotFound if there is no such message.
func ReadMessage(ctx context.Context, client *dynamodb.Client, table, account, message string) (Message, error) {
	found, err := rows.ReadBatch(ctx, client, table, []rows.Item{rows.MessageKey(account, message)}, shown)
	if err != nil {
		return Message{}, fmt.Errorf("a message: %w", err)
	}
	if len(found) == 0 {
		return Message{}, ErrNotFound
	}
	return show(message, found[0])
}

// ReadContent reads what a message says. The credentials of the client are for the account's files.
func ReadContent(ctx context.Context, client *s3.Client, bucket, account string, m Message) (contract.Content, error) {
	data, err := files.ReadContent(ctx, client, bucket, files.Name(account, m.ID, m.content.ID, m.content.hash))
	if err != nil {
		return contract.Content{}, err
	}
	// ingest checked it before it stored the message, and to do so again would only take time.
	var content contract.Content
	if err := json.Unmarshal(data, &content); err != nil {
		return contract.Content{}, errors.New("a stored content.json can't be read") // the cause could have a value in it
	}
	return content, nil
}

// show gives the message in a row that intake wrote.
func show(id string, row rows.Item) (Message, error) {
	at, err := time.Parse(time.RFC3339Nano, text(row["sortAt"]))
	if err != nil {
		return Message{}, errors.New("a message's row has no time")
	}
	variables, hints := fields(row["variables"]), fields(row["hints"])
	m := Message{
		ID: id, Type: text(row["type"]), Direction: contract.Direction(text(row["direction"])), SortAt: at.UTC(),
		Title: text(row["title"]), ParticipantCount: number(row["participantCount"]), Read: yes(row["read"]),
		SenderVerified: contract.Verified(text(row["senderVerified"])), Suspect: yes(variables[contract.VariableSuspect]),
		Truncated: yes(hints["truncated"]), Lossy: yes(hints["lossy"]), FileCount: number(row["fileCount"]),
		content: file(row["content"]),
	}
	if m.content.ID == "" || m.content.hash == "" {
		return Message{}, errors.New("a message's row has no content")
	}
	for _, value := range list(row["participants"]) {
		p := fields(value)
		address := fields(p["address"])
		m.Participants = append(m.Participants, contract.Participant{
			Role: contract.Role(text(p["role"])), Name: text(p["name"]),
			Address: contract.Address{Kind: text(address["kind"]), Value: text(address["value"])},
		})
	}
	for _, value := range list(row["deliveredTo"]) {
		m.DeliveredTo = append(m.DeliveredTo, text(value))
	}
	for _, value := range list(row["files"]) {
		m.Files = append(m.Files, file(value))
	}
	return m, nil
}

func file(value types.AttributeValue) File {
	f := fields(value)
	hash, _ := f["hash"].(*types.AttributeValueMemberB)
	if hash == nil {
		hash = &types.AttributeValueMemberB{}
	}
	return File{
		ID: text(f["id"]), Role: text(f["role"]), Name: text(f["name"]), MediaType: text(f["mediaType"]),
		Charset: text(f["charset"]), Size: number(f["size"]), hash: hex.EncodeToString(hash.Value),
	}
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}

func yes(value types.AttributeValue) bool {
	v, ok := value.(*types.AttributeValueMemberBOOL)
	return ok && v.Value
}

func number(value types.AttributeValue) int64 {
	if v, ok := value.(*types.AttributeValueMemberN); ok {
		if n, err := strconv.ParseInt(v.Value, 10, 64); err == nil {
			return n
		}
	}
	return 0
}

func list(value types.AttributeValue) []types.AttributeValue {
	if v, ok := value.(*types.AttributeValueMemberL); ok {
		return v.Value
	}
	return nil
}

func fields(value types.AttributeValue) rows.Item {
	if v, ok := value.(*types.AttributeValueMemberM); ok {
		return v.Value
	}
	return nil
}
