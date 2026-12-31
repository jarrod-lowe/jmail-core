// Package modify makes the changes to threads that a person asks for: it moves them, marks them read or unread, and puts
// labels on them and takes them off.
// "Places" in ORGANISING.md says what a move is. "Read state" in DATA-MODEL.md says which message a mark is on, and
// "Commits" there how a repeated request is known.
//
// Its errors never have anything of a message in them, so they can be logged.
package modify

import (
	"cmp"
	"context"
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
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threading"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"golang.org/x/sync/errgroup"
)

const pageSize = 20

const (
	// atOnce is the most threads that are read together, and so the most in a transaction. A thread that changes needs 3 rows
	// or more, so not many more would fit in it.
	atOnce = 32
	// sideBySide is how many threads have their keys pointed at them again at the same time.
	sideBySide = 8
	// enough is the time that there must be left to start on another piece. One has a transaction, a few reads, and up to a
	// second to tell the listeners.
	enough = 3 * time.Second
)

// ErrUnfinished is the error when the time was nearly up. Some of the changes may be saved, and the same request with the same
// key does the rest.
var ErrUnfinished = errors.New("there was no time for all the changes")

// LabelError is the error for labels that can't be put on or taken off, as the account has none with their IDs. A deleted one
// can be taken off, but not put on.
type LabelError struct{ Labels []LabelAt }

func (e *LabelError) Error() string { return "the account hasn't got some of the labels" }

// LabelAt says where a request has a label: in which change, whether it is to be put on, and where among those.
type LabelAt struct {
	Change int
	On     bool
	Index  int
}

// Change is what to do with one thread, and any of it can be left out.
type Change struct {
	Thread string
	Place  string // empty if it isn't to move
	Read   *bool  // nil if it isn't to be marked
	// Arrived is the thread's lists.Arrived, as far as the person knew. So they haven't seen what has a higher number. Only
	// a move and marking read use it.
	Arrived int64
	// The IDs of labels, each once: the account's own, or those that labels.IsByHand says.
	PutOn, TakeOff []string
}

// Result is what became of one thread.
type Result struct {
	Thread *lists.Thread // as it is now. It is nil if there is no such thread
	// If one of these is so, nothing of its change was made.
	Conflict      bool // messages had come in that the person didn't know of
	TooManyLabels bool // it would have more than lists.MaxOwn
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

// Do makes the changes, less those that are refused, as their Result says. No thread may be in it twice. It saves them in pieces, one transaction
// after another, with as many threads in each as fit: see "Commits" in DATA-MODEL.md.
//
// The key is the client's own for the request. If this account had the same request with it in the last 24 hours, Do goes on
// from where that got to. If that had finished, nothing changes. So a thread is never changed twice, and its result is the
// same, with the thread as it is now. Do fails with repeats.ErrKeyUsed if the key came with another request, and with a
// LabelError, before anything is saved, if it names labels that there aren't. If one is deleted while Do runs, that is only
// so of the threads that are left. After any other
// error some of the changes may have been made, and Do can be called again: with commit.ErrConflict it lost to other changes
// every time, and with ErrUnfinished the context's time was nearly up.
func (m *Modifier) Do(ctx context.Context, key string, changes []Change) ([]Result, error) {
	request, err := hashOf(changes)
	if err != nil {
		return nil, err
	}
	var at progress
	// A repeat must not point keys again, nor fail as a label has been deleted since.
	if slices.ContainsFunc(changes, func(c Change) bool { return c.comesOut() || len(c.PutOn)+len(c.TakeOff) > 0 }) {
		if at, err = m.progressOf(ctx, key, request, len(changes)); err != nil {
			return nil, err
		}
		if err := m.checkLabels(ctx, changes, at.done); err != nil {
			return nil, err
		}
	}
	results := make([]*Result, len(changes))
	for pointed := 0; at.done < len(changes); {
		if end, ok := ctx.Deadline(); ok && time.Until(end) < enough {
			return nil, ErrUnfinished
		}
		to := min(at.done+atOnce, len(changes))
		if err := m.beforeMoves(ctx, changes[min(max(at.done, pointed), to):to]); err != nil {
			return nil, err
		}
		pointed = to
		next, saved, err := m.savePiece(ctx, key, request, changes, at.done, to)
		if err != nil {
			return nil, err
		}
		for i := range saved {
			results[at.done+i] = &saved[i]
		}
		at = next
	}
	return m.all(ctx, changes, results, at)
}

// checkLabels fails if a change from this one on names a label that there isn't.
func (m *Modifier) checkLabels(ctx context.Context, changes []Change, from int) error {
	var ids []string
	for _, c := range changes[from:] {
		ids = append(ids, slices.DeleteFunc(slices.Concat(c.PutOn, c.TakeOff), labels.Is)...)
	}
	slices.Sort(ids)
	found, err := ownlabels.Find(ctx, m.client, m.table, m.account, slices.Compact(ids)...)
	if err != nil {
		return err
	}
	var wrong []LabelAt
	for i, c := range changes[from:] {
		for n, id := range c.PutOn {
			if label, ok := found[id]; !labels.Is(id) && (!ok || !label.Deleted.IsZero()) {
				wrong = append(wrong, LabelAt{from + i, true, n})
			}
		}
		for n, id := range c.TakeOff {
			if _, ok := found[id]; !labels.Is(id) && !ok {
				wrong = append(wrong, LabelAt{from + i, false, n})
			}
		}
	}
	if wrong != nil {
		return &LabelError{wrong}
	}
	return nil
}

// savePiece saves the next piece: as many as fit of the changes from one to another. It gives how far the request then is, and
// the results of those that it saved. That is none if another send of the request had got further already.
func (m *Modifier) savePiece(
	ctx context.Context, key string, request []byte, changes []Change, from, to int,
) (at progress, saved []Result, err error) {
	err = commit.New(m.client, m.table, m.account, m.listeners).Do(ctx, func(ctx context.Context, tx *commit.Tx) (err error) {
		a := attempt{Modifier: m, tx: tx}
		at, saved, err = a.piece(ctx, key, request, changes, from, to)
		return err
	})
	return at, saved, err
}

// all gives every result. Those that this call didn't save are of threads that an earlier one did, so they are read.
func (m *Modifier) all(ctx context.Context, changes []Change, known []*Result, at progress) ([]Result, error) {
	results, index := make([]Result, len(changes)), map[string]int{}
	var keys []rows.Item
	for i, c := range changes {
		if known[i] != nil {
			results[i] = *known[i]
			continue
		}
		index[rows.ThreadPartition(m.account, c.Thread)] = i
		keys = append(keys, rows.ThreadKey(m.account, c.Thread))
	}
	found, err := rows.ReadBatch(ctx, m.client, m.table, keys, nil)
	if err != nil {
		return nil, fmt.Errorf("the threads of a repeat: %w", err)
	}
	for _, row := range found {
		i := index[text(row[rows.PK])]
		shown, err := lists.Show(m.account, row)
		if err != nil {
			return nil, err
		}
		results[i] = Result{
			Thread: &shown, Conflict: slices.Contains(at.refused, changes[i].Thread), TooManyLabels: slices.Contains(at.full, changes[i].Thread),
		}
	}
	return results, nil
}

// progress is how far a request is. Its changes are made in their order.
type progress struct {
	done int // how many of its changes are made or refused
	// The threads that were refused, by the reason.
	refused []string // a Conflict
	full    []string // TooManyLabels
}

// The names of these in the row of a request. There is no done in one that is finished, or that is from before step 5.5.
const (
	done      = "done"
	conflicts = "conflicts"
	full      = "tooManyLabels"
)

// progressIn reads it from the row of a request, which has so many changes.
func progressIn(row rows.Item, request []byte, now time.Time, changes int) (progress, error) {
	repeat, err := repeats.Is(row, request, now)
	if err != nil || !repeat {
		return progress{}, err
	}
	at := progress{done: changes}
	if so, ok := row[done].(*types.AttributeValueMemberN); ok {
		if at.done, err = strconv.Atoi(so.Value); err != nil {
			return progress{}, fmt.Errorf("how far a request is: %w", err)
		}
	}
	at.refused, at.full = textsIn(row[conflicts]), textsIn(row[full])
	return at, nil
}

func (at progress) row(account, key string, request []byte, now time.Time, changes int) rows.Item {
	row := repeats.Row(account, key, request, now)
	if at.done < changes {
		row[done] = rows.Number(int64(at.done))
	}
	if len(at.refused) > 0 {
		row[conflicts] = listOf(textsOf(at.refused))
	}
	if len(at.full) > 0 {
		row[full] = listOf(textsOf(at.full))
	}
	return row
}

// progressOf reads it when no change relies on it.
func (m *Modifier) progressOf(ctx context.Context, key string, request []byte, changes int) (progress, error) {
	reply, err := m.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &m.table, Key: rows.RequestKey(m.account, key), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return progress{}, fmt.Errorf("read whether a request is a repeat: %w", err)
	}
	return progressIn(reply.Item, request, m.now(), changes)
}

// hashOf is the same for two requests that ask for the same.
func hashOf(changes []Change) ([]byte, error) {
	type change struct {
		Thread  string
		Place   string `json:",omitzero"`
		Read    bool
		Arrived int64
		Unread  bool     `json:",omitzero"` // to mark unread, with something else. A move alone has no Read either
		PutOn   []string `json:",omitzero"`
		TakeOff []string `json:",omitzero"`
	}
	asked := struct {
		Call    string // as a key is for all the calls of an account
		Threads []change
	}{Call: "threads:modify"}
	for _, c := range changes {
		one := change{Thread: c.Thread, Place: c.Place, Read: c.Read != nil && *c.Read, PutOn: c.PutOn, TakeOff: c.TakeOff}
		one.Unread = c.Read != nil && !*c.Read && (c.Place != "" || len(c.PutOn)+len(c.TakeOff) > 0)
		if one.Read || c.Place != "" {
			one.Arrived = c.Arrived
		}
		asked.Threads = append(asked.Threads, one)
	}
	return repeats.Hash(asked)
}

// comesOut says whether the change can take a thread out of spam or trash.
func (c Change) comesOut() bool { return c.Place != "" && !isHidden(c.Place) }

// beforeMoves points the keys of threads that are to leave spam or trash at them again, so that replies find them. They
// don't all fit in the transaction that moves the threads. It is for changes that aren't made yet.
func (m *Modifier) beforeMoves(ctx context.Context, changes []Change) error {
	var keys []rows.Item
	moves := map[string]Change{} // by the partition of the thread
	for _, c := range changes {
		if c.comesOut() {
			keys = append(keys, rows.ThreadKey(m.account, c.Thread))
			moves[rows.ThreadPartition(m.account, c.Thread)] = c
		}
	}
	threads, err := rows.ReadBatch(ctx, m.client, m.table, keys, []string{rows.PK, lists.Labels, arrived, "count"})
	if err != nil {
		return fmt.Errorf("the threads to move: %w", err)
	}
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(sideBySide)
	for _, row := range threads {
		ready := func(thread rows.Item) bool { return isHidden(lists.Place(thread)) }
		if !ready(row) {
			continue
		}
		c := moves[text(row[rows.PK])]
		group.Go(func() error {
			if _, tooMany, err := m.unseen(ctx, c, row); err != nil || tooMany { // if there are too many, it won't move
				return err
			}
			// It changes only keys, which no client sees, so its log names no thread.
			return threading.PointAgain(
				ctx, m.client, m.table, m.account, c.Thread, ready, func() rows.Item { return m.log(nil, nil) }, m.listeners)
		})
	}
	return group.Wait()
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
	rules             []rules.Rule           // the account's, once hasRules
	hasRules          bool
}

// piece makes as many as fit of the changes from one to another, in their order. It makes none if the request isn't as far as
// from, as another send of it is ahead, or as its row has gone.
func (a *attempt) piece(ctx context.Context, key string, request []byte, changes []Change, from, to int) (progress, []Result, error) {
	before, err := a.get(ctx, rows.RequestKey(a.account, key))
	if err != nil {
		return progress{}, nil, err
	}
	at, err := progressIn(before, request, a.now(), len(changes))
	if err != nil || at.done != from {
		return at, nil, err
	}
	if err := a.fetch(ctx, changes[from:to]); err != nil {
		return progress{}, nil, err
	}
	var results []Result
	for i, c := range changes[from:to] {
		var result Result
		messages, threads := len(a.messages), len(a.threads)
		fits, err := a.tx.Try(func() (err error) {
			result, err = a.one(ctx, from+i, c)
			return err
		})
		if err != nil {
			return progress{}, nil, err
		}
		if !fits {
			a.messages, a.threads = a.messages[:messages], a.threads[:threads]
			break
		}
		results = append(results, result)
		if result.Conflict {
			at.refused = append(at.refused, c.Thread)
		}
		if result.TooManyLabels {
			at.full = append(at.full, c.Thread)
		}
	}
	if len(results) == 0 {
		return progress{}, nil, errors.New("the change to one thread doesn't fit in a transaction")
	}
	at.done += len(results)
	// The key is kept even if nothing changes. A repeat could come after another change, and undo that.
	a.tx.Put(at.row(a.account, key, request, a.now(), len(changes)))
	a.tx.Log(a.log(a.messages, a.threads))
	return at, results, nil
}

// fetch reads what the changes are most likely to need: the threads, the labels to put on, and the newest message of each
// thread to be marked.
func (a *attempt) fetch(ctx context.Context, changes []Change) error {
	var keys []rows.Item
	for _, c := range changes {
		keys = append(keys, rows.ThreadKey(a.account, c.Thread))
		for _, id := range c.PutOn {
			if !labels.Is(id) {
				keys = append(keys, rows.LabelKey(a.account, id))
			}
		}
	}
	if err := a.tx.Fetch(ctx, keys); err != nil {
		return err
	}
	keys = nil
	for _, c := range changes {
		if c.Read == nil {
			continue
		}
		thread := a.tx.Fetched(rows.ThreadKey(a.account, c.Thread))
		if newest := text(thread[lastIn]); newest != "" {
			message, err := messageAt(newest)
			if err != nil {
				return err
			}
			keys = append(keys, rows.MessageKey(a.account, message))
		}
	}
	return a.tx.Fetch(ctx, keys)
}

// one makes the change to one thread, all of it or nothing. It is the nth of the request.
func (a *attempt) one(ctx context.Context, n int, c Change) (Result, error) {
	thread, err := a.get(ctx, rows.ThreadKey(a.account, c.Thread))
	if err != nil || thread == nil {
		return Result{}, err
	}
	after, moved, marked := thread, false, false
	refuse := func(why Result) (Result, error) {
		shown, err := lists.Show(a.account, thread)
		why.Thread = &shown
		return why, err
	}
	if c.Place != "" && c.Place != lists.Place(thread) {
		var refused bool
		if after, refused, err = a.move(ctx, c, thread); err != nil {
			return Result{}, err
		}
		if refused {
			return refuse(Result{Conflict: true})
		}
		moved = true
	}
	after, labelled, tooMany, err := a.label(ctx, n, c, after)
	if err != nil {
		return Result{}, err
	}
	if tooMany {
		return refuse(Result{TooManyLabels: true})
	}
	if c.Read != nil {
		if after, marked, err = a.mark(ctx, c, after); err != nil {
			return Result{}, err
		}
	}
	if moved || labelled || marked {
		if err := a.save(c.Thread, thread, after); err != nil {
			return Result{}, err
		}
	}
	shown, err := lists.Show(a.account, after)
	return Result{Thread: &shown}, err
}

// label puts labels on the thread and takes them off, and gives its row as it then is. It says whether that changes
// anything, or that the thread would have too many. A label that is put on has to be there when the change is saved. That costs
// a row for each such label, but only one for all the threads of the piece, and none for a label that the thread has.
func (a *attempt) label(ctx context.Context, n int, c Change, thread rows.Item) (after rows.Item, changes, tooMany bool, err error) {
	after = thread
	for _, id := range c.TakeOff {
		if lists.Has(after, id) {
			after, changes = lists.TakeOff(after, id, lists.ByYou), true
		}
	}
	puts := false
	for i, id := range c.PutOn {
		if lists.Has(after, id) {
			continue
		}
		if !labels.Is(id) {
			err := ownlabels.MustBeThere(ctx, a.tx, a.account, id)
			if errors.Is(err, ownlabels.ErrNone) {
				err = &LabelError{[]LabelAt{{n, true, i}}}
			}
			if err != nil {
				return nil, false, false, err
			}
			puts = true
		}
		after, changes = lists.PutOn(after, id, lists.ByYou, a.now().UnixMilli()), true
	}
	return after, changes, puts && lists.Own(after) > lists.MaxOwn, nil
}

// move gives the thread's row as it is after the move to another place. If messages have come in that the person didn't know of, they
// would never see them. So the rules then run for those, as though they had come just after the move, and the thread can end
// up somewhere else. In trash and spam no rule would bring it back, so that move is refused.
func (a *attempt) move(ctx context.Context, c Change, thread rows.Item) (after rows.Item, refused bool, err error) {
	unseen, tooMany, err := a.unseen(ctx, c, thread)
	if err != nil {
		return nil, false, err
	}
	if tooMany || len(unseen) > 0 && isHidden(c.Place) {
		return thread, true, nil
	}
	// Read once, for all the threads of the piece. If the thread that they were read for then doesn't fit, the change no longer
	// relies on them, but no other thread is tried after it either.
	if len(unseen) > 0 && !a.hasRules {
		if a.rules, err = ownrules.Running(ctx, a.tx, a.client, a.table, a.account, ownrules.Arrives); err != nil {
			return nil, false, err
		}
		a.hasRules = true
	}
	now := a.now().UnixMilli()
	after, err = intake.PlaceAgain(ctx, a.tx, a.rules, a.account, c.Thread, lists.Move(thread, c.Place, lists.ByYou, now), unseen, now)
	return after, false, err
}

// maxUnseen is the most messages that a move runs the rules for again.
const maxUnseen = 100

// unseen gives the rows of the messages that came in to a thread and that the person didn't know of, in the order that they
// came, or says that there are too many. As with members, a commit can use it if it has read the thread's row.
func (m *Modifier) unseen(ctx context.Context, c Change, thread rows.Item) (found []rows.Item, tooMany bool, err error) {
	if lists.Arrived(thread) <= c.Arrived {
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
	number  int64 // see lists.Arrived. It is 0 for one of the account's own, and for one from before step 5.4
}

// knows says whether the person had seen the message.
func (c Change) knows(m member) bool { return m.number <= c.Arrived }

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
			message, err := messageAt(strings.TrimPrefix(text(row[rows.SK]), "M#"))
			if err != nil {
				return nil, err
			}
			members = append(members, member{message: message, number: number(row[arrived])})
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

// The names in a thread's row of the position of the last message that came in, and of its number. When a
// rule marks read, lastIn can be an earlier one. There is none if nothing came in, or in a thread from before step 4.4.
const (
	lastIn  = "lastIn"
	arrived = "arrived"
)

// save writes the thread's row, and those of its lists.
func (a *attempt) save(id string, before, after rows.Item) error {
	after[rows.Rev] = rows.Text(a.tx.Rev()) // as Put writes it. It says that a message of the thread changed, too
	a.tx.Put(after)
	a.threads = append(a.threads, rows.Text(id))
	return lists.Update(a.tx, a.account, id, before, after)
}

// mark marks a message, so that the thread is read or unread, and gives the thread's row as it then is. It says whether
// anything changes: a message can without its thread.
func (a *attempt) mark(ctx context.Context, c Change, thread rows.Item) (after rows.Item, changes bool, err error) {
	newest, read := text(thread[lastIn]), *c.Read
	if newest == "" { // nothing came in, so the thread can't be unread
		return thread, false, nil
	}
	message, err := messageAt(newest)
	if err != nil {
		return nil, false, err
	}
	row, err := a.get(ctx, rows.MessageKey(a.account, message))
	if err != nil {
		return nil, false, err
	}
	isNewest := !read || c.knows(member{number: number(row[arrived])})
	if !isNewest {
		if message, err = a.newestSeen(ctx, c); err != nil || message == "" {
			return thread, false, err
		}
		if row, err = a.get(ctx, rows.MessageKey(a.account, message)); err != nil {
			return nil, false, err
		}
	}
	if row == nil || text(row["thread"]) != c.Thread {
		return nil, false, errors.New("a thread's message isn't there, or is in another")
	}
	after = maps.Clone(thread)
	if isNewest {
		after["unread"] = yes(!read)
	}
	if is(row["read"]) == read && is(after["unread"]) == is(thread["unread"]) {
		return thread, false, nil
	}
	row["read"] = yes(read)
	a.tx.Put(row)
	a.messages = append(a.messages, rows.Text(message))
	return after, true, nil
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

// messageAt gives the message that is at a position that rows.Position made.
func messageAt(position string) (string, error) {
	ms, message, ok := strings.Cut(position, "#")
	if _, err := strconv.ParseInt(ms, 10, 64); err != nil || !ok {
		return "", errors.New("the position of a message isn't one")
	}
	return message, nil
}

func textsIn(value types.AttributeValue) (ids []string) {
	if list, ok := value.(*types.AttributeValueMemberL); ok {
		for _, id := range list.Value {
			ids = append(ids, text(id))
		}
	}
	return ids
}

func textsOf(ids []string) []types.AttributeValue {
	values := make([]types.AttributeValue, len(ids))
	for i, id := range ids {
		values[i] = rows.Text(id)
	}
	return values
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
