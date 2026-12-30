// Package modify makes the changes to threads that a person asks for. So far it marks them read or unread. "Read state"
// in DATA-MODEL.md says which message that marks, and "Commits" there how a repeated request is known.
//
// Its errors never have anything of a message in them, so they can be logged.
package modify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	remembered = 24 * time.Hour // how long a repeat is known
	pageSize   = 20
)

// ErrKeyUsed is the error for a key that came with another request.
var ErrKeyUsed = errors.New("the key was used for another request")

// Change is what to do with one thread.
type Change struct {
	Thread string
	Read   bool
	// Seen is when the thread's latest message was, as far as the person knew. Only marking read uses it.
	Seen time.Time
}

// Modifier changes the threads of one account.
type Modifier struct {
	client         *dynamodb.Client
	table, account string
	user           string // the ID of the person who asks
	now            func() time.Time
}

// New makes a Modifier. The client's credentials are what limit it to the account.
func New(client *dynamodb.Client, table, account, user string) *Modifier {
	return &Modifier{client: client, table: table, account: account, user: user, now: time.Now}
}

// Do makes all the changes, or none, and gives each thread as it then is. A thread that isn't there is nil. No thread may
// be in it twice, and at most 10 fit in a transaction: see "Commits" in DATA-MODEL.md.
//
// The key is the client's own for the request. If this account had the same request with it in the last 24 hours, nothing
// changes. It fails with ErrKeyUsed if that was another request, and with commit.ErrConflict if it lost to other changes
// every time. After any other error the changes may have been made, and it can be called again.
func (m *Modifier) Do(ctx context.Context, key string, changes []Change) ([]*lists.Thread, error) {
	request, err := hashOf(changes)
	if err != nil {
		return nil, err
	}
	var threads []*lists.Thread
	err = commit.New(m.client, m.table, m.account).Do(ctx, func(ctx context.Context, tx *commit.Tx) error {
		a := attempt{Modifier: m, tx: tx}
		var err error
		threads, err = a.decide(ctx, key, request, changes)
		return err
	})
	if err != nil {
		return nil, err
	}
	return threads, nil
}

// hashOf is the same for two requests that ask for the same.
func hashOf(changes []Change) ([]byte, error) {
	type change struct {
		Thread string
		Read   bool
		Seen   int64
	}
	asked := struct {
		Call    string // as a key is for all the calls of an account
		Threads []change
	}{Call: "threads:modify"}
	for _, c := range changes {
		one := change{Thread: c.Thread, Read: c.Read}
		if c.Read {
			one.Seen = c.Seen.UnixMilli()
		}
		asked.Threads = append(asked.Threads, one)
	}
	data, err := json.Marshal(asked, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("a request as JSON: %w", err)
	}
	hash := sha256.Sum256(data)
	return hash[:], nil
}

// attempt is one attempt at the transaction.
type attempt struct {
	*Modifier
	tx                *commit.Tx
	messages, threads []types.AttributeValue // the IDs of those that it changes
}

func (a *attempt) decide(ctx context.Context, key string, request []byte, changes []Change) ([]*lists.Thread, error) {
	repeat, err := a.isRepeat(ctx, key, request)
	if err != nil {
		return nil, err
	}
	threads := make([]*lists.Thread, len(changes))
	for i, c := range changes {
		row, err := a.get(ctx, rows.ThreadKey(a.account, c.Thread))
		if err != nil {
			return nil, err
		}
		if row == nil {
			continue
		}
		if !repeat {
			if row, err = a.mark(ctx, c, row); err != nil {
				return nil, err
			}
		}
		shown, err := lists.Show(a.account, row)
		if err != nil {
			return nil, err
		}
		threads[i] = &shown
	}
	if repeat {
		return threads, nil
	}
	// The key is kept even if nothing changes. A repeat could come after another change, and undo that.
	kept := rows.RequestKey(a.account, key)
	kept["request"] = &types.AttributeValueMemberB{Value: request}
	kept[rows.TTL] = rows.Number(a.now().Add(remembered).Unix())
	a.tx.Put(kept)
	a.tx.Log(rows.Item{ // IDs only, as it goes to others
		"at": rows.Number(a.now().UnixMilli()), "who": rows.Text("user#" + a.user),
		"messages": listOf(a.messages), "threads": listOf(a.threads), "events": listOf(nil),
	})
	return threads, nil
}

// isRepeat says whether the account has had this request with this key. DynamoDB can take days to remove a row that has
// expired, so one that is still there counts for nothing.
func (a *attempt) isRepeat(ctx context.Context, key string, request []byte) (bool, error) {
	row, err := a.get(ctx, rows.RequestKey(a.account, key))
	if err != nil || row == nil {
		return false, err
	}
	expires, _ := row[rows.TTL].(*types.AttributeValueMemberN)
	before, _ := row["request"].(*types.AttributeValueMemberB)
	if expires == nil || before == nil {
		return false, errors.New("the row of a repeated request isn't as core wrote it")
	}
	if at, err := strconv.ParseInt(expires.Value, 10, 64); err != nil || at <= a.now().Unix() {
		return false, err
	}
	if !bytes.Equal(before.Value, request) {
		return false, ErrKeyUsed
	}
	return true, nil
}

// mark marks the thread read or unread, and gives its row as it then is.
func (a *attempt) mark(ctx context.Context, c Change, thread rows.Item) (rows.Item, error) {
	newest := text(thread["lastIn"])
	if newest == "" { // nothing came in, so the thread can't be unread. One stored before step 4.4 doesn't say
		return thread, nil
	}
	at, message, err := split(newest)
	if err != nil {
		return nil, err
	}
	isNewest := true
	if c.Read && at > c.Seen.UnixMilli() {
		isNewest = false
		if message, err = a.newestSeen(ctx, c.Thread, c.Seen); err != nil || message == "" {
			return thread, err
		}
	}
	row, err := a.get(ctx, rows.MessageKey(a.account, message))
	if err != nil {
		return nil, err
	}
	if row == nil || text(row["thread"]) != c.Thread {
		return nil, errors.New("a thread's message isn't there, or is in another")
	}
	after := maps.Clone(thread)
	if isNewest {
		after["unread"] = yes(!c.Read)
	}
	if is(row["read"]) == c.Read && is(after["unread"]) == is(thread["unread"]) {
		return thread, nil
	}
	row["read"] = yes(c.Read)
	a.tx.Put(row)
	after[rows.Rev] = rows.Text(a.tx.Rev()) // as Put writes it. It says that a message of the thread changed, too
	a.tx.Put(after)
	if err := lists.Update(a.tx, a.account, c.Thread, thread, after); err != nil {
		return nil, err
	}
	a.messages = append(a.messages, rows.Text(message))
	a.threads = append(a.threads, rows.Text(c.Thread))
	return after, nil
}

// newestSeen is the newest message that had come to the account by then, or none. The commit doesn't check this query, and
// needn't: whatever adds a message to the thread changes the thread's row, which it does check.
func (a *attempt) newestSeen(ctx context.Context, thread string, seen time.Time) (string, error) {
	pages := dynamodb.NewQueryPaginator(a.client, &dynamodb.QueryInput{
		TableName:              &a.table,
		KeyConditionExpression: aws.String(rows.PK + " = :pk AND " + rows.SK + " BETWEEN :from AND :to"),
		ExpressionAttributeValues: rows.Item{
			":pk": rows.Text(rows.ThreadPartition(a.account, thread)), ":from": rows.Text("M#"),
			":to": rows.MessageInThread(a.account, thread, "~", seen)[rows.SK], // ~ is after every ID
		},
		ScanIndexForward: aws.Bool(false), ConsistentRead: aws.Bool(true), Limit: aws.Int32(pageSize),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return "", fmt.Errorf("read a thread's messages: %w", err)
		}
		ids, keys := make([]string, len(page.Items)), make([]rows.Item, len(page.Items))
		for i, member := range page.Items {
			if _, ids[i], err = split(strings.TrimPrefix(text(member[rows.SK]), "M#")); err != nil {
				return "", err
			}
			keys[i] = rows.MessageKey(a.account, ids[i])
		}
		found, err := rows.ReadBatch(ctx, a.client, a.table, keys, []string{rows.PK, "direction"})
		if err != nil {
			return "", fmt.Errorf("a thread's messages: %w", err)
		}
		in := map[string]bool{}
		for _, row := range found {
			in[text(row[rows.PK])] = text(row["direction"]) == string(contract.DirectionIn)
		}
		for _, id := range ids {
			if in[rows.MessagePartition(a.account, id)] {
				return id, nil
			}
		}
	}
	return "", nil
}

func (a *attempt) get(ctx context.Context, key rows.Item) (rows.Item, error) {
	return a.tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
}

// split takes apart what rows.Position made.
func split(position string) (at int64, message string, err error) {
	ms, message, ok := strings.Cut(position, "#")
	if at, err = strconv.ParseInt(ms, 10, 64); err != nil || !ok {
		return 0, "", errors.New("the position of a message isn't one")
	}
	return at, message, nil
}

func listOf(values []types.AttributeValue) types.AttributeValue {
	if values == nil {
		values = []types.AttributeValue{} // nil would be sent as no value at all
	}
	return &types.AttributeValueMemberL{Value: values}
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}

func is(value types.AttributeValue) bool {
	v, ok := value.(*types.AttributeValueMemberBOOL)
	return ok && v.Value
}

func yes(b bool) types.AttributeValue { return &types.AttributeValueMemberBOOL{Value: b} }
