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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/files"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/unseen"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	pageSize  = 50
	maxBodies = 5
)

// ErrNotFound is the error for a thread, a message or a version that isn't there.
var ErrNotFound = errors.New("there is no such thing")

// Thread is a thread with some of its messages.
type Thread struct {
	lists.Thread
	Messages []Message // the newest first
	More     bool      // it has older ones
	Next     string    // the cursor of the page with those, if there are more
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
	Seen                      bool     // only Read gives it, as the thread's row says it
	SenderVerified            contract.Verified
	SenderKind                contract.SenderKind
	About                     *contract.About
	Suspect, Truncated, Lossy bool
	Files                     []File // the first of them
	FileCount                 int64
	EditedAt                  time.Time // when somebody last changed what it says, or zero
	CanChange                 bool      // whether a person can change what it says
	Vectors                   int64     // how many the search index can have of it, as the version that had the most of them
	Envelope                  string    // what the file with its whole envelope is called, for intake.StoredEnvelope
	content                   File
	position                  string
}

// Cursor is for the page of what comes after the message in its thread.
func (m Message) Cursor() string { return rows.Cursor(m.position) }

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
	rows.PK, "type", "thread", "direction", "sortAt", "title", "participants", "participantCount", "deliveredTo",
	"senderVerified", "senderKind", "about", "variables", "hints", "files", "fileCount", "content", "envelope",
	"audience", "saves", "editedAt", "vectors",
}

// ownParts are the parts of a thread's row that Read needs, each once, as DynamoDB takes no name twice.
var ownParts = slices.Compact(slices.Sorted(slices.Values(slices.Concat(lists.Shown, unseen.Needs))))

// Read reads a thread and a page of its messages: the newest, or with a cursor those that it is for. It fails with
// ErrNotFound if there is no such thread.
func Read(ctx context.Context, client *dynamodb.Client, table, account, thread, before string) (Thread, error) {
	own, members, err := members(ctx, client, table, account, thread, before)
	if err != nil {
		return Thread{}, err
	}
	shownThread, err := lists.Show(account, own)
	if err != nil {
		return Thread{}, err
	}
	read := Thread{Thread: shownThread, More: len(members) > pageSize}
	members = members[:min(len(members), pageSize)]

	positions, ids, keys := make([]string, len(members)), make([]string, len(members)), make([]rows.Item, len(members))
	isUnseen := make([]bool, len(members))
	for i, member := range members {
		positions[i] = strings.TrimPrefix(text(member[rows.SK]), rows.InThread) // <time>#<message>
		isUnseen[i] = unseen.Is(own, positions[i], number(member["arrived"]))
		_, ids[i], _ = strings.Cut(positions[i], "#")
		keys[i] = rows.MessageKey(account, ids[i])
	}
	if read.More {
		read.Next = rows.Cursor(positions[pageSize-1])
	}
	found, err := rows.ReadBatch(ctx, client, table, keys, shown)
	if err != nil {
		return Thread{}, fmt.Errorf("a thread's messages: %w", err)
	}
	byPartition := make(map[string]rows.Item, len(found))
	for _, row := range found {
		byPartition[text(row[rows.PK])] = row
	}
	for i, id := range ids {
		row := byPartition[rows.MessagePartition(account, id)]
		if text(row["thread"]) != thread { // it has gone since the query, or is in another thread now
			continue
		}
		message, err := show(id, row)
		if err != nil {
			return Thread{}, err
		}
		message.position, message.Seen = positions[i], !isUnseen[i]
		read.Messages = append(read.Messages, message)
	}
	return read, nil
}

// members reads a thread's own row, and the rows that put the messages of a page in it, with one more if there are more.
func members(
	ctx context.Context, client *dynamodb.Client, table, account, thread, before string,
) (own rows.Item, members []rows.Item, err error) {
	query := &dynamodb.QueryInput{
		TableName:                 &table,
		KeyConditionExpression:    aws.String(rows.PK + " = :pk"),
		ExpressionAttributeValues: rows.Item{":pk": rows.Text(rows.ThreadPartition(account, thread))},
		// Backwards, so the thread's own row comes first, as META is after every M#, and then the newest messages.
		ScanIndexForward: aws.Bool(false),
		ConsistentRead:   aws.Bool(true),
		Limit:            aws.Int32(1 + pageSize + 1), // one more, to know whether there are more
	}
	if before != "" { // the thread's own row isn't among these
		found, err := rows.ReadBatch(ctx, client, table, []rows.Item{rows.ThreadKey(account, thread)}, ownParts)
		if err != nil {
			return nil, nil, fmt.Errorf("a thread's own row: %w", err)
		}
		if len(found) == 0 {
			return nil, nil, ErrNotFound
		}
		own = found[0]
		query.KeyConditionExpression = aws.String(rows.PK + " = :pk AND " + rows.SK + " < :before")
		query.ExpressionAttributeValues[":before"] = rows.Text(rows.InThread + rows.FromCursor(before))
		query.Limit = aws.Int32(pageSize + 1)
	}
	reply, err := client.Query(ctx, query)
	if err != nil {
		return nil, nil, fmt.Errorf("read a thread: %w", err)
	}
	if own != nil {
		return own, reply.Items, nil
	}
	if len(reply.Items) == 0 || text(reply.Items[0][rows.SK]) != text(rows.ThreadKey(account, thread)[rows.SK]) {
		return nil, nil, ErrNotFound
	}
	return reply.Items[0], reply.Items[1:], nil
}

// MessageIDs gives the IDs of a thread's messages in this time, the newest first, and no more than most. No since or before is
// no limit.
func MessageIDs(
	ctx context.Context, client *dynamodb.Client, table, account, thread string, since, before time.Time, most int,
) ([]string, error) {
	from, to := rows.InThread, rows.InThread+":" // which is after any digit
	if !since.IsZero() {
		from += strings.TrimSuffix(rows.Position(since, ""), "#") // which is before any of that time
	}
	if !before.IsZero() {
		to = rows.InThread + strings.TrimSuffix(rows.Position(before, ""), "#")
	}
	var ids []string
	pages := dynamodb.NewQueryPaginator(client, &dynamodb.QueryInput{
		TableName: &table, KeyConditionExpression: aws.String(rows.PK + " = :pk AND " + rows.SK + " BETWEEN :from AND :to"),
		ExpressionAttributeValues: rows.Item{
			":pk": rows.Text(rows.ThreadPartition(account, thread)), ":from": rows.Text(from), ":to": rows.Text(to),
		},
		ScanIndexForward: aws.Bool(false), ConsistentRead: aws.Bool(true), Limit: aws.Int32(int32(most)), //nolint:gosec // it is a small constant
	})
	for pages.HasMorePages() && len(ids) < most {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("read which messages a thread has: %w", err)
		}
		for _, member := range page.Items {
			_, id, _ := strings.Cut(strings.TrimPrefix(text(member[rows.SK]), rows.InThread), "#")
			ids = append(ids, id)
		}
	}
	return ids[:min(len(ids), most)], nil
}

// Opened is which messages of a page a client needs the bodies of when somebody opens it: the thread's latest, if the page
// starts with that, and then the newest that are unseen. It gives their places in the list, in that order.
func Opened(messages []Message, withLatest bool) []int {
	var opened []int
	for i, m := range messages {
		if (withLatest && i == 0 || !m.Seen) && len(opened) < maxBodies {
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
		Title: text(row["title"]), ParticipantCount: number(row["participantCount"]),
		SenderVerified: contract.Verified(text(row["senderVerified"])), Suspect: yes(variables[contract.VariableSuspect]),
		Truncated: yes(hints["truncated"]), Lossy: yes(hints["lossy"]), FileCount: number(row["fileCount"]),
		Envelope: text(row["envelope"]), content: file(row["content"]),
	}
	if m.content.ID == "" || m.content.hash == "" {
		return Message{}, errors.New("a message's row has no content")
	}
	m.CanChange, m.Vectors = intake.WrittenHere(row), number(row["vectors"])
	if edited, err := time.Parse(time.RFC3339Nano, text(row["editedAt"])); err == nil {
		m.EditedAt = edited.UTC()
	}
	m.SenderKind, m.About = lists.Sender(&types.AttributeValueMemberM{Value: row})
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
