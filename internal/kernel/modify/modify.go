// Package modify makes the changes to threads that a person asks for. So far it moves them, and marks them read or unread.
// "Places" in ORGANISING.md says what a move is. "Read state" in DATA-MODEL.md says which message a mark is on, and
// "Commits" there how a repeated request is known.
//
// Its errors never have anything of a message in them, so they can be logged.
package modify

import (
	"bytes"
	"cmp"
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
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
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
	// Arrived is the thread's lists.Arrived, as far as the person knew. So they haven't seen what has a higher number. Marking
	// unread doesn't use it.
	Arrived *int64
	// Seen is the old way to say so, if there is no Arrived: when the thread's latest message was. It misses one that came
	// late, or in the same millisecond. A later change removes it, once the web app gives Arrived.
	Seen time.Time
}

// Result is what became of one thread.
type Result struct {
	Thread   *lists.Thread // as it is now. It is nil if there is no such thread
	Conflict bool          // it didn't move, as messages had come in that the person didn't know of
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
		// It is only there if the request has it, so that one from before core took it still has the same hash.
		Arrived *int64 `json:",omitzero"`
	}
	asked := struct {
		Call    string // as a key is for all the calls of an account
		Threads []change
	}{Call: "threads:modify"}
	for _, c := range changes {
		one := change{Thread: c.Thread, Place: c.Place, Read: c.Read}
		if c.Read || c.Place != "" {
			if one.Arrived = c.Arrived; c.Arrived == nil {
				one.Seen = c.Seen.UnixMilli()
			}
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
	threads, err := rows.ReadBatch(ctx, m.client, m.table, keys, []string{rows.PK, lists.Labels, arrived, "count", "lastAt"})
	if err != nil {
		return fmt.Errorf("the threads to move: %w", err)
	}
	for _, row := range threads {
		c := moves[text(row[rows.PK])]
		ready := func(thread rows.Item) bool { return isHidden(lists.Place(thread)) }
		if !ready(row) {
			continue
		}
		if _, tooMany, err := m.unseen(ctx, c, row); err != nil {
			return err
		} else if tooMany { // so it won't move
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
			row, results[i].Conflict, err = a.move(ctx, c, row)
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

// move moves the thread, and gives its row as it then is. If messages have come in that the person didn't know of, they
// would never see them. So the rules then run for those, as though they had come just after the move, and the thread can end
// up somewhere else. In trash and spam no rule would bring it back, so that move is refused.
func (a *attempt) move(ctx context.Context, c Change, thread rows.Item) (after rows.Item, refused bool, err error) {
	if lists.Place(thread) == c.Place {
		return thread, false, nil
	}
	unseen, tooMany, err := a.unseen(ctx, c, thread)
	if err != nil {
		return nil, false, err
	}
	if tooMany || len(unseen) > 0 && isHidden(c.Place) {
		return thread, true, nil
	}
	now := a.now().UnixMilli()
	after, err = intake.PlaceAgain(ctx, a.tx, a.account, c.Thread, lists.Move(thread, c.Place, lists.ByYou, now), unseen, now)
	if err != nil {
		return nil, false, err
	}
	after, err = a.save(c.Thread, thread, after)
	return after, false, err
}

// maxUnseen is the most messages that a move runs the rules for again.
const maxUnseen = 100

// unseen gives the rows of the messages that came in to a thread and that the person didn't know of, in the order that they
// came, or says that there are too many. As with members, a commit can use it if it has read the thread's row.
func (m *Modifier) unseen(ctx context.Context, c Change, thread rows.Item) (found []rows.Item, tooMany bool, err error) {
	if c.Arrived != nil && lists.Arrived(thread) <= *c.Arrived || c.Arrived == nil && number(thread["lastAt"]) <= c.Seen.UnixMilli() {
		return nil, false, nil
	}
	members, err := m.members(ctx, c.Thread)
	if err != nil {
		return nil, false, err
	}
	members = slices.DeleteFunc(members, c.knows)
	slices.SortStableFunc(members, func(a, b member) int { return cmp.Compare(a.number, b.number) })
	for some := range slices.Chunk(members, maxUnseen) {
		messages, err := m.incoming(ctx, c.Thread, some, intake.PlaceAgainNeeds)
		if err != nil {
			return nil, false, err
		}
		if found = append(found, messages...); len(found) > maxUnseen {
			return nil, true, nil
		}
	}
	return found, false, nil
}

// member is a message in a thread.
type member struct {
	message string
	at      int64
	number  int64 // see lists.Arrived. It is 0 for one of the account's own, and for one from before step 5.4
}

// knows says whether the person had seen the message.
func (c Change) knows(m member) bool {
	if c.Arrived != nil {
		return m.number <= *c.Arrived
	}
	return m.at <= c.Seen.UnixMilli()
}

// members gives all the messages of a thread, the oldest first. A commit doesn't check this query, and needn't: whatever
// adds a message to the thread changes the thread's row, which it does check.
func (m *Modifier) members(ctx context.Context, thread string) ([]member, error) {
	pages := dynamodb.NewQueryPaginator(m.client, &dynamodb.QueryInput{
		TableName:              &m.table,
		KeyConditionExpression: aws.String(rows.PK + " = :pk AND " + rows.SK + " BETWEEN :from AND :to"),
		ExpressionAttributeValues: rows.Item{
			":pk": rows.Text(rows.ThreadPartition(m.account, thread)), ":from": rows.Text("M#"), ":to": rows.Text("M#~"), // ~ is after every digit
		},
		ConsistentRead: aws.Bool(true),
	})
	var members []member
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("read a thread's messages: %w", err)
		}
		for _, row := range page.Items {
			at, message, err := split(strings.TrimPrefix(text(row[rows.SK]), "M#"))
			if err != nil {
				return nil, err
			}
			members = append(members, member{message: message, at: at, number: number(row[arrived])})
		}
	}
	return members, nil
}

// incoming reads these parts of the rows of up to 100 messages, in the same order, less those that didn't come in.
func (m *Modifier) incoming(ctx context.Context, thread string, members []member, parts []string) ([]rows.Item, error) {
	keys, order := make([]rows.Item, len(members)), map[string]int{}
	for i, one := range members {
		keys[i] = rows.MessageKey(m.account, one.message)
		order[rows.MessagePartition(m.account, one.message)] = i
	}
	found, err := rows.ReadBatch(ctx, m.client, m.table, keys, append([]string{"thread"}, parts...))
	if err != nil {
		return nil, fmt.Errorf("a thread's messages: %w", err)
	}
	found = slices.DeleteFunc(found, func(row rows.Item) bool {
		return text(row["direction"]) != string(contract.DirectionIn) || text(row["thread"]) != thread
	})
	slices.SortFunc(found, func(a, b rows.Item) int { return cmp.Compare(order[text(a[rows.PK])], order[text(b[rows.PK])]) })
	return found, nil
}

// The names in a thread's row of the position of the last message that came in, less those that a rule marked read, and of
// the number of the last one. There is no lastIn if nothing came in, or in a thread from before step 4.4.
const (
	lastIn  = "lastIn"
	arrived = "arrived"
)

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
	row, err := a.get(ctx, rows.MessageKey(a.account, message))
	if err != nil {
		return nil, err
	}
	isNewest := !c.Read || c.knows(member{at: at, number: number(row[arrived])})
	if !isNewest {
		if message, err = a.newestSeen(ctx, c); err != nil || message == "" {
			return thread, err
		}
		if row, err = a.get(ctx, rows.MessageKey(a.account, message)); err != nil {
			return nil, err
		}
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

// newestSeen is the last message to come in of those that the person knew of, or none.
func (a *attempt) newestSeen(ctx context.Context, c Change) (string, error) {
	members, err := a.members(ctx, c.Thread)
	if err != nil {
		return "", err
	}
	members = slices.DeleteFunc(members, func(m member) bool { return !c.knows(m) })
	slices.Reverse(members)
	slices.SortStableFunc(members, func(a, b member) int { return cmp.Compare(b.number, a.number) })
	if len(members) > 0 && members[0].number > 0 {
		return members[0].message, nil
	}
	// They have no numbers, so any can be the account's own.
	for some := range slices.Chunk(members, pageSize) {
		messages, err := a.incoming(ctx, c.Thread, some, []string{rows.PK, "direction"})
		if err != nil {
			return "", err
		}
		if len(messages) > 0 {
			return strings.TrimPrefix(text(messages[0][rows.PK]), rows.MessagePartition(a.account, "")), nil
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

func number(value types.AttributeValue) int64 {
	if v, ok := value.(*types.AttributeValueMemberN); ok {
		n, _ := strconv.ParseInt(v.Value, 10, 64) // core wrote it
		return n
	}
	return 0
}

func is(value types.AttributeValue) bool {
	v, ok := value.(*types.AttributeValueMemberBOOL)
	return ok && v.Value
}

func yes(b bool) types.AttributeValue { return &types.AttributeValueMemberBOOL{Value: b} }
