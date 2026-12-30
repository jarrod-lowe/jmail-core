// Package modify makes the changes to threads that a person asks for. So far it moves them, and marks them read or unread.
// "Places" in ORGANISING.md says what a move is. "Read state" in DATA-MODEL.md says which message a mark is on, and
// "Commits" there how a repeated request is known.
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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threading"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	remembered = 24 * time.Hour // how long a repeat is known
	pageSize   = 20
)

// ErrKeyUsed is the error for a key that came with another request.
var ErrKeyUsed = errors.New("the key was used for another request")

// Change is what to do with one thread: to move it to a place, or if there is none, to mark it read or unread.
type Change struct {
	Thread string
	Place  string
	Read   bool
	// Seen is when the thread's latest message was, as far as the person knew. Marking unread doesn't use it.
	Seen time.Time
}

// Result is what became of one thread.
type Result struct {
	Thread   *lists.Thread // as it is now. It is nil if there is no such thread
	Conflict bool          // it didn't move, as a message had come in that the person didn't know of
}

// Modifier changes the threads of one account.
type Modifier struct {
	client         *dynamodb.Client
	table, account string
	user           string // the ID of the person who asks
	listeners      commit.Listeners
	now            func() time.Time
}

// New makes a Modifier. The client's credentials are what limit it to the account. The listeners hear which threads changed.
func New(client *dynamodb.Client, table, account, user string, listeners commit.Listeners) *Modifier {
	return &Modifier{client: client, table: table, account: account, user: user, listeners: listeners, now: time.Now}
}

// Do makes all the changes, or none, less the moves that are a Conflict. No thread may be in it twice, and at most 10 fit
// in a transaction: see "Commits" in DATA-MODEL.md.
//
// The key is the client's own for the request. If this account had the same request with it in the last 24 hours, nothing
// changes, and the results are the same with the threads as they are now. It fails with ErrKeyUsed if that was another
// request, and with commit.ErrConflict if it lost to other changes every time. After any other error the changes may have
// been made, and it can be called again.
func (m *Modifier) Do(ctx context.Context, key string, changes []Change) ([]Result, error) {
	request, err := hashOf(changes)
	if err != nil {
		return nil, err
	}
	if err := m.beforeMoves(ctx, key, request, changes); err != nil {
		return nil, err
	}
	var results []Result
	err = commit.New(m.client, m.table, m.account, m.listeners).Do(ctx, func(ctx context.Context, tx *commit.Tx) error {
		a := attempt{Modifier: m, tx: tx}
		var err error
		results, err = a.decide(ctx, key, request, changes)
		return err
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// hashOf is the same for two requests that ask for the same.
func hashOf(changes []Change) ([]byte, error) {
	type change struct {
		Thread string
		Place  string `json:",omitzero"`
		Read   bool
		Seen   int64
	}
	asked := struct {
		Call    string // as a key is for all the calls of an account
		Threads []change
	}{Call: "threads:modify"}
	for _, c := range changes {
		one := change{Thread: c.Thread, Place: c.Place, Read: c.Read}
		if c.Read || c.Place != "" {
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

// beforeMoves points the keys of threads that are to leave spam or trash at them again, so that replies find them. They
// don't all fit in the transaction that moves the threads. It does nothing for a repeat.
func (m *Modifier) beforeMoves(ctx context.Context, key string, request []byte, changes []Change) error {
	changes = slices.DeleteFunc(slices.Clone(changes), func(c Change) bool { return c.Place == "" || isHidden(c.Place) })
	if len(changes) == 0 {
		return nil
	}
	reply, err := m.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &m.table, Key: rows.RequestKey(m.account, key), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return fmt.Errorf("read whether a request is a repeat: %w", err)
	}
	if repeat, err := m.isRepeat(reply.Item, request); err != nil || repeat {
		return err
	}
	keys := make([]rows.Item, len(changes))
	moves := map[string]Change{} // by the partition of the thread
	for i, c := range changes {
		keys[i] = rows.ThreadKey(m.account, c.Thread)
		moves[rows.ThreadPartition(m.account, c.Thread)] = c
	}
	threads, err := rows.ReadBatch(ctx, m.client, m.table, keys, []string{rows.PK, lists.Labels, lastIn})
	if err != nil {
		return fmt.Errorf("the threads to move: %w", err)
	}
	for _, row := range threads {
		c := moves[text(row[rows.PK])]
		ready := func(thread rows.Item) bool {
			unseen, err := hasUnseen(thread, c.Seen)
			return err == nil && !unseen && isHidden(lists.Place(thread))
		}
		if !ready(row) {
			continue
		}
		// It changes only keys, which no client sees, so its log names no thread.
		err := threading.PointAgain(ctx, m.client, m.table, m.account, c.Thread, ready, func() rows.Item { return m.log(nil, nil) }, m.listeners)
		if err != nil {
			return err
		}
	}
	return nil
}

// isHidden says whether a place is one where people don't look for mail that they want.
func isHidden(place string) bool { return place == labels.Trash || place == labels.Spam }

// log says who made a change, and what it changed. It has IDs only, as it goes to others.
func (m *Modifier) log(messages, threads []types.AttributeValue) rows.Item {
	return rows.Item{
		"at": rows.Number(m.now().UnixMilli()), "who": rows.Text("user#" + m.user),
		"messages": listOf(messages), "threads": listOf(threads), "events": listOf(nil),
	}
}

// attempt is one attempt at the transaction.
type attempt struct {
	*Modifier
	tx                *commit.Tx
	messages, threads []types.AttributeValue // the IDs of those that it changes
}

func (a *attempt) decide(ctx context.Context, key string, request []byte, changes []Change) ([]Result, error) {
	before, err := a.get(ctx, rows.RequestKey(a.account, key))
	if err != nil {
		return nil, err
	}
	repeat, err := a.isRepeat(before, request)
	if err != nil {
		return nil, err
	}
	results := make([]Result, len(changes))
	var refused []types.AttributeValue // the threads that didn't move
	for i, c := range changes {
		row, err := a.get(ctx, rows.ThreadKey(a.account, c.Thread))
		if err != nil {
			return nil, err
		}
		switch {
		case row == nil:
			continue
		case repeat:
			results[i].Conflict = wasRefused(before, c.Thread)
		case c.Place != "":
			row, results[i].Conflict, err = a.move(c, row)
		default:
			row, err = a.mark(ctx, c, row)
		}
		if err != nil {
			return nil, err
		}
		if results[i].Conflict {
			refused = append(refused, rows.Text(c.Thread))
		}
		shown, err := lists.Show(a.account, row)
		if err != nil {
			return nil, err
		}
		results[i].Thread = &shown
	}
	if repeat {
		return results, nil
	}
	// The key is kept even if nothing changes. A repeat could come after another change, and undo that.
	kept := rows.RequestKey(a.account, key)
	kept["request"] = &types.AttributeValueMemberB{Value: request}
	kept[rows.TTL] = rows.Number(a.now().Add(remembered).Unix())
	if refused != nil {
		kept[conflicts] = listOf(refused)
	}
	a.tx.Put(kept)
	a.tx.Log(a.log(a.messages, a.threads))
	return results, nil
}

// conflicts is, in the row of a request, the IDs of the threads that didn't move.
const conflicts = "conflicts"

func wasRefused(request rows.Item, thread string) bool {
	list, _ := request[conflicts].(*types.AttributeValueMemberL)
	return list != nil && slices.ContainsFunc(list.Value, func(v types.AttributeValue) bool { return text(v) == thread })
}

// isRepeat says whether this is the row that an earlier one of the same request left. DynamoDB can take days to remove a
// row that has expired, so one that is still there counts for nothing.
func (m *Modifier) isRepeat(row rows.Item, request []byte) (bool, error) {
	if row == nil {
		return false, nil
	}
	expires, _ := row[rows.TTL].(*types.AttributeValueMemberN)
	before, _ := row["request"].(*types.AttributeValueMemberB)
	if expires == nil || before == nil {
		return false, errors.New("the row of a repeated request isn't as core wrote it")
	}
	if at, err := strconv.ParseInt(expires.Value, 10, 64); err != nil || at <= m.now().Unix() {
		return false, err
	}
	if !bytes.Equal(before.Value, request) {
		return false, ErrKeyUsed
	}
	return true, nil
}

// move moves the thread, and gives its row as it then is. It is refused if a message has come in that the person didn't
// know of, which they would never see. Step 5.4 works out where such a thread belongs instead.
func (a *attempt) move(c Change, thread rows.Item) (after rows.Item, refused bool, err error) {
	if lists.Place(thread) == c.Place {
		return thread, false, nil
	}
	if unseen, err := hasUnseen(thread, c.Seen); err != nil || unseen {
		return thread, unseen, err
	}
	after, err = a.save(c.Thread, thread, lists.Move(thread, c.Place, lists.ByYou, a.now().UnixMilli()))
	return after, false, err
}

// lastIn is, in a thread's row, the position of the newest message that came in. There is none if nothing did, and in a
// thread from before step 4.4.
const lastIn = "lastIn"

// hasUnseen says whether a message has come in to the thread since then.
func hasUnseen(thread rows.Item, seen time.Time) (bool, error) {
	newest := text(thread[lastIn])
	if newest == "" {
		return false, nil
	}
	at, _, err := split(newest)
	return at > seen.UnixMilli(), err
}

// save writes the thread's row, and those of its lists.
func (a *attempt) save(id string, before, after rows.Item) (rows.Item, error) {
	after[rows.Rev] = rows.Text(a.tx.Rev()) // as Put writes it. It says that a message of the thread changed, too
	a.tx.Put(after)
	if err := lists.Update(a.tx, a.account, id, before, after); err != nil {
		return nil, err
	}
	a.threads = append(a.threads, rows.Text(id))
	return after, nil
}

// mark marks the thread read or unread, and gives its row as it then is.
func (a *attempt) mark(ctx context.Context, c Change, thread rows.Item) (rows.Item, error) {
	newest := text(thread[lastIn])
	if newest == "" { // nothing came in, so the thread can't be unread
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
	a.messages = append(a.messages, rows.Text(message))
	return a.save(c.Thread, thread, after)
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
