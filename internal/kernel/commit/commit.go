// Package commit is the one way to change anything that a client can see. "Commits" in DATA-MODEL.md
// describes it. A change reads rows and decides, and all it writes goes in one transaction, which goes
// through only if every row it read is still as it was. If one isn't, the change starts again.
//
// What it doesn't do:
//
//   - It checks only what Get read. There is no query, as a condition can't say that no row was added to
//     a list. So put a row that every such change writes beside the list, and Get that.
//   - The reads of one attempt can be from different moments. A decision made from such a mix is never
//     saved, but an error that decide returns is passed on without checking.
//   - It doesn't make sure that clients hear of a change. It tells the Listeners once, for a second at most, and a
//     client that heard nothing finds out when it next looks. So a change never fails because of that.
//   - It doesn't split a change. DynamoDB refuses more than 100 rows, those only read included, or 4 MB. Whoever has
//     more to change makes several, and Try says how much fits in each.
//
// After a change went through, Do gives the Listeners the IDs of the threads that it changed: those in the field "threads"
// of what Log got. So every change is sent, with no more work for whoever makes it. One that names labels in the field
// "labels", or contacts in "contacts", is sent too, though it may have no threads. Nothing is sent for a change that writes
// nothing, such as a repeat, that names none of those, that didn't go through, or that may not have.
package commit

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	mathrand "math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	rev       = rows.Rev
	restarts  = 8
	firstWait = 25 * time.Millisecond // the most before the first restart. It doubles each time
	longest   = time.Second
	logKept   = 30 * 24 * time.Hour
	tellFor   = time.Second // the most that a call waits for the Listeners
	maxRows   = 100         // in a transaction, as DynamoDB says
	maxBytes  = 3_500_000   // the same, less some, as DynamoDB's limit is 4 MB and size is only about right

	threads  = "threads"  // in what Log gets, the IDs of the threads that changed
	labels   = "labels"   // the same for the account's own labels
	contacts = "contacts" // and for its contacts
	happened = "events"   // the list of what happened, each with a name

	// What Log adds, which the event of a table in rdk/main.yaml is made of.
	accountID  = "account"
	commitID   = "commit"     // the row's own sort key
	eventNames = "eventNames" // each name in the events once, as a filter can't look into a list of maps
)

// ErrConflict is the error when other changes got in the way every time. Nothing was saved.
var ErrConflict = errors.New("other changes kept getting in the way")

// Listeners are the clients that are open and listen to an account.
type Listeners interface {
	// Changed tells them which threads of the account changed. There are none if it was the account's labels or contacts, and
	// a change to both calls it twice. It has to
	// stop when the context ends. Its error is logged, so it may not have the ID of an account or a thread in it. There are
	// never more threads than rows in a transaction, which is 100, so their IDs are about 3 KB at most.
	Changed(ctx context.Context, account string, threads []string) error
}

// Nobody is for changes that no client needs to hear of, such as those in a test. Anything else gives New real Listeners.
var Nobody Listeners = nobody{}

type nobody struct{}

func (nobody) Changed(context.Context, string, []string) error { return nil }

// Committer saves changes to one account.
type Committer struct {
	client    *dynamodb.Client
	table     string
	account   string
	listeners Listeners
	wait      func(ctx context.Context, restart int) error
}

// New makes a Committer. The client's credentials are what limit it to the account. The listeners hear of each change. If
// they are nil, Do changes nothing and fails, so that nobody forgets them: Nobody says that it is on purpose.
func New(client *dynamodb.Client, table, account string, listeners Listeners) *Committer {
	return &Committer{client: client, table: table, account: account, listeners: listeners, wait: wait}
}

// Do makes one change. It calls decide, which reads and says what to write, and then saves it all or
// none of it. It may call decide up to 9 times, so decide must do nothing else that lasts, and must
// start afresh each time. If decide writes nothing, nothing is saved.
//
// After an error other than ErrConflict, such as a lost connection, the change may have been saved.
// Do doesn't try again then, as the change could be made twice, and tells the listeners nothing.
func (c *Committer) Do(ctx context.Context, decide func(context.Context, *Tx) error) error {
	if c.listeners == nil {
		return errors.New("a Committer has no Listeners: commit.Nobody is for when that is on purpose")
	}
	for restart := 0; ; restart++ {
		tx := &Tx{c: c, rev: rand.Text(), fetched: map[key]rows.Item{}, rows: map[key]*row{}}
		if err := decide(ctx, tx); err != nil {
			return err
		}
		items, err := tx.items()
		if err != nil || len(items) == 0 {
			return err
		}
		// The SDK gives each call a token, and repeats it with the same one if the reply is lost. So
		// DynamoDB makes the change once, and still says that it went through.
		_, err = c.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
		if err == nil {
			if len(tx.threads) > 0 {
				c.tell(ctx, tx.threads)
			}
			if tx.others { // one message can't say both
				c.tell(ctx, nil)
			}
			return nil
		}
		if !conflict(err) {
			return fmt.Errorf("save a change: %w", err)
		}
		if restart == restarts {
			return fmt.Errorf("%w: %w", ErrConflict, err)
		}
		if err := c.wait(ctx, restart); err != nil {
			return err
		}
	}
}

// tell tells the listeners of a change that went through. It does so even if whoever asked for the change has gone, as
// others are listening.
func (c *Committer) tell(ctx context.Context, changed []string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tellFor)
	defer cancel()
	if err := c.listeners.Changed(ctx, c.account, changed); err != nil {
		slog.WarnContext(ctx, "clients may not have heard of a change", "error", err)
	}
}

// conflict says whether a transaction did nothing, and may go through if the change starts again.
func conflict(err error) bool {
	var cancelled *types.TransactionCanceledException
	if !errors.As(err, &cancelled) {
		return false
	}
	found := false
	for _, reason := range cancelled.CancellationReasons {
		switch aws.ToString(reason.Code) {
		case "", "None":
		case "ConditionalCheckFailed", "TransactionConflict", "ThrottlingError", "ProvisionedThroughputExceeded":
			found = true
		default:
			return false
		}
	}
	return found
}

func wait(ctx context.Context, restart int) error {
	timer := time.NewTimer(mathrand.N(min(firstWait<<restart, longest))) //nolint:gosec // a wait is no secret
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Tx is one attempt at a change. Use it from one goroutine at a time.
//
// A mistake in how it is used, or a read that failed, makes Do return an error and save nothing, even
// if decide carries on. The errors never give a row's key, as it can hold an address.
type Tx struct {
	c       *Committer
	rev     string
	fetched map[key]rows.Item // what Fetch read, and nil for a row that isn't there
	rows    map[key]*row
	order   []key
	logged  bool
	// threads are the IDs of those that the log says changed, for the listeners.
	threads []string
	others  bool     // whether the log names any label or contact
	also    []string // the labels that AlsoChanged named
	err     error
}

type key struct{ pk, sk string }

type row struct {
	read  bool
	found rows.Item // what Get found, or nil
	write write
	put   rows.Item
	add   map[string]int64
}

type write int

const (
	nothing write = iota
	put
	remove
	add
)

// Rev is the rev that every row this attempt writes gets. A row that carries another's, as a label row
// does its thread's, has the right one without more ado.
func (tx *Tx) Rev() string { return tx.rev }

// Get reads a row, or gives nil if there is none. The change is saved only if that is still so. A
// second Get of a row gives the same answer, even after a write to it.
func (tx *Tx) Get(ctx context.Context, pk, sk string) (rows.Item, error) {
	r := tx.row(key{pk, sk})
	if r.read {
		return copyItem(r.found), nil
	}
	found, had := tx.fetched[key{pk, sk}]
	if !had {
		reply, err := tx.c.client.GetItem(ctx, &dynamodb.GetItemInput{
			TableName:      &tx.c.table,
			Key:            rows.Item{rows.PK: rows.Text(pk), rows.SK: rows.Text(sk)},
			ConsistentRead: aws.Bool(true),
		})
		if err != nil {
			return nil, tx.fail(fmt.Errorf("read a row for a change: %w", err))
		}
		found = reply.Item
	}
	if len(found) > 0 {
		if _, ok := found[rev].(*types.AttributeValueMemberS); !ok {
			return nil, tx.fail(errors.New("a row has no rev, so a change can't rely on it"))
		}
		r.found = found
	}
	r.read = true
	return copyItem(r.found), nil
}

// Fetch reads rows together, a hundred at a time, so that Get needs no read of its own for them. The change relies only on those that
// Get then gives. The rows are as they were at the time of the Fetch, so a query that has to come after the read of a row
// has to come after this.
func (tx *Tx) Fetch(ctx context.Context, keys []rows.Item) error {
	wanted := map[key]rows.Item{}
	for _, k := range keys {
		at, err := keyOf(k)
		if err != nil {
			return tx.fail(err)
		}
		if _, had := tx.fetched[at]; !had {
			wanted[at] = k
		}
	}
	var found []rows.Item
	for some := range slices.Chunk(slices.Collect(maps.Values(wanted)), rows.MaxBatch) {
		page, err := rows.ReadBatch(ctx, tx.c.client, tx.c.table, some, nil)
		if err != nil {
			return tx.fail(fmt.Errorf("rows for a change: %w", err))
		}
		found = append(found, page...)
	}
	for at := range wanted {
		tx.fetched[at] = nil
	}
	for _, row := range found {
		at, err := keyOf(row)
		if err != nil {
			return tx.fail(err)
		}
		tx.fetched[at] = row
	}
	return nil
}

// Fetched is a row as Fetch read it, or nil. It is only to say what else to fetch, as the change doesn't rely on it.
func (tx *Tx) Fetched(k rows.Item) rows.Item {
	at, err := keyOf(k)
	if err != nil {
		_ = tx.fail(err)
	}
	return copyItem(tx.fetched[at])
}

// Try does a part of the change, if it fits in a transaction with what there is already and the log. If not, the change is
// as though it hadn't been tried, and doesn't rely on what the part read. The part can't be the log.
func (tx *Tx) Try(part func() error) (fits bool, err error) {
	also, order, had := len(tx.also), len(tx.order), make(map[key]*row, len(tx.rows))
	for k, r := range tx.rows {
		was := *r
		was.add = maps.Clone(r.add)
		had[k] = &was
	}
	if err := part(); err != nil {
		return false, err
	}
	bytes := 0
	for _, r := range tx.rows {
		bytes += max(size(r.found), size(r.put))
	}
	if len(tx.rows) < maxRows && bytes <= maxBytes { // less than, as the log is a row too
		return true, nil
	}
	tx.also, tx.order, tx.rows = tx.also[:also], tx.order[:order], had
	return false, nil
}

// size is about how many bytes a row has, as DynamoDB counts them.
func size(item rows.Item) (bytes int) {
	for name, value := range item {
		bytes += len(name) + sizeOf(value)
	}
	return bytes
}

func sizeOf(value types.AttributeValue) (bytes int) {
	switch v := value.(type) {
	case *types.AttributeValueMemberS:
		return len(v.Value)
	case *types.AttributeValueMemberB:
		return len(v.Value)
	case *types.AttributeValueMemberM:
		return 3 + len(v.Value) + size(v.Value)
	case *types.AttributeValueMemberL:
		for _, one := range v.Value {
			bytes += 1 + sizeOf(one)
		}
		return 3 + bytes
	default: // a number has at most 21, and core has no sets
		return 21
	}
}

// Put writes a whole row that Get has read, or found absent. The last write to a row counts.
func (tx *Tx) Put(item rows.Item) { tx.replace(item, true) }

// PutUnread writes a row without checking what was there. It is only for a row that another decides, which
// Get has read: a label row is always as its thread's row says.
func (tx *Tx) PutUnread(item rows.Item) { tx.replace(item, false) }

// Delete removes a row that Get has read.
func (tx *Tx) Delete(pk, sk string) { tx.set(key{pk, sk}, remove, true) }

// DeleteUnread removes a row, if it is there, without checking. It is for the same rows as PutUnread.
func (tx *Tx) DeleteUnread(pk, sk string) { tx.set(key{pk, sk}, remove, false) }

// Add adds to numbers in a row, which needs no Get. An absent row or number starts from 0. Adding to the
// same row again adds both. DynamoDB's numbers don't wrap at 64 bits, so whoever reads a fingerprint has
// to take it modulo 2^64.
func (tx *Tx) Add(pk, sk string, numbers map[string]int64) {
	r := tx.set(key{pk, sk}, add, false)
	if r.add == nil {
		r.add = map[string]int64{}
	}
	for name, n := range numbers {
		r.add[name] += n
	}
	if len(r.add) == 0 {
		_ = tx.fail(errors.New("a change adds nothing to a row"))
	}
}

// AlsoChanged is for a change that changes some of the account's own labels besides what it is about. Log then names those too,
// so this has to come before it.
func (tx *Tx) AlsoChanged(ids ...string) {
	if tx.logged {
		_ = tx.fail(errors.New("a change is logged before all of it is known"))
	}
	tx.also = append(tx.also, ids...)
}

// Log says what the change did, in the row that feeds the events. Every change that writes needs exactly one. The field
// "threads" is the list of the IDs of all threads that a client would now see differently, and the listeners get it. "labels"
// and "contacts" are the same for the account's own labels and its contacts, of which the listeners hear only that something
// changed. "events" is the list of
// what others may want to hear of, each with a "name". Log itself adds which account and commit it is, and those names.
func (tx *Tx) Log(fields rows.Item) {
	if tx.logged {
		_ = tx.fail(errors.New("a change is logged twice"))
	}
	tx.logged = true
	if len(tx.also) > 0 {
		named, err := textsIn(fields[labels])
		if err != nil {
			_ = tx.fail(err)
		}
		list := &types.AttributeValueMemberL{}
		for _, id := range append(named, tx.also...) {
			list.Value = append(list.Value, rows.Text(id))
		}
		fields = maps.Clone(fields)
		if fields == nil {
			fields = rows.Item{}
		}
		fields[labels] = list
	}
	var err error
	if tx.threads, err = textsIn(fields[threads]); err != nil {
		_ = tx.fail(err)
	}
	for _, name := range []string{labels, contacts} {
		changed, err := textsIn(fields[name])
		if err != nil {
			_ = tx.fail(err)
		}
		tx.others = tx.others || len(changed) > 0
	}
	names, err := namesOf(fields[happened])
	if err != nil {
		_ = tx.fail(err)
	}
	id := uuid.NewV7().String()
	item := rows.Item{}
	maps.Copy(item, fields)
	maps.Copy(item, rows.LogKey(tx.c.account, id))
	item[accountID], item[commitID] = rows.Text(tx.c.account), rows.Text(id)
	delete(item, eventNames)
	if len(names) > 0 {
		item[eventNames] = &types.AttributeValueMemberL{Value: names}
	}
	item[rows.TTL] = number(time.Now().Add(logKept).Unix())
	tx.PutUnread(item)
}

func (tx *Tx) replace(item rows.Item, needsRead bool) {
	at, err := keyOf(item)
	if err != nil {
		_ = tx.fail(err)
		return
	}
	r := tx.set(at, put, needsRead)
	r.put = copyItem(item)
	r.put[rev] = rows.Text(tx.rev)
}

func keyOf(item rows.Item) (key, error) {
	pk, ok1 := item[rows.PK].(*types.AttributeValueMemberS)
	sk, ok2 := item[rows.SK].(*types.AttributeValueMemberS)
	if !ok1 || !ok2 {
		return key{}, errors.New("a change has a row with no key")
	}
	return key{pk.Value, sk.Value}, nil
}

func (tx *Tx) set(k key, w write, needsRead bool) *row {
	r := tx.row(k)
	if needsRead && !r.read {
		_ = tx.fail(errors.New("a change writes a row that it didn't read"))
	}
	if r.write != nothing && (r.write == add) != (w == add) {
		_ = tx.fail(errors.New("a change both adds to a row and replaces or removes it"))
	}
	r.write = w
	return r
}

func (tx *Tx) row(k key) *row {
	r, ok := tx.rows[k]
	if !ok {
		r = &row{}
		tx.rows[k] = r
		tx.order = append(tx.order, k)
	}
	return r
}

// fail keeps the first error, for Do.
func (tx *Tx) fail(err error) error {
	if tx.err == nil {
		tx.err = err
	}
	return err
}

// items are the parts of the transaction: one for each row, and none if nothing is written.
func (tx *Tx) items() ([]types.TransactWriteItem, error) {
	if tx.err != nil {
		return nil, tx.err
	}
	items := make([]types.TransactWriteItem, 0, len(tx.order))
	writes := false
	for _, k := range tx.order {
		r := tx.rows[k]
		writes = writes || r.write != nothing
		items = append(items, tx.item(k, r))
	}
	if !writes {
		return nil, nil
	}
	if !tx.logged {
		return nil, errors.New("a change isn't logged")
	}
	return items, nil
}

func (tx *Tx) item(k key, r *row) types.TransactWriteItem {
	table := &tx.c.table
	where := rows.Item{rows.PK: rows.Text(k.pk), rows.SK: rows.Text(k.sk)}
	condition, values := r.unchanged()
	switch r.write {
	case put:
		return types.TransactWriteItem{Put: &types.Put{
			TableName: table, Item: r.put, ConditionExpression: condition, ExpressionAttributeValues: values,
		}}
	case remove:
		return types.TransactWriteItem{Delete: &types.Delete{
			TableName: table, Key: where, ConditionExpression: condition, ExpressionAttributeValues: values,
		}}
	case add:
		if values == nil {
			values = rows.Item{}
		}
		values[":rev"] = rows.Text(tx.rev)
		names := map[string]string{}
		var adds []string
		for i, name := range slices.Sorted(maps.Keys(r.add)) {
			n := strconv.Itoa(i)
			names["#a"+n] = name
			values[":a"+n] = number(r.add[name])
			adds = append(adds, "#a"+n+" :a"+n)
		}
		return types.TransactWriteItem{Update: &types.Update{
			TableName: table, Key: where, ConditionExpression: condition, ExpressionAttributeValues: values,
			ExpressionAttributeNames: names,
			UpdateExpression:         aws.String("SET rev = :rev ADD " + strings.Join(adds, ", ")),
		}}
	default:
		return types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{
			TableName: table, Key: where, ConditionExpression: condition, ExpressionAttributeValues: values,
		}}
	}
}

// unchanged is the condition that a row is still as Get found it. There is none for a row it didn't read.
func (r *row) unchanged() (condition *string, values rows.Item) {
	switch {
	case !r.read:
		return nil, nil
	case r.found == nil:
		return aws.String("attribute_not_exists(PK)"), nil
	default:
		return aws.String("rev = :was"), rows.Item{":was": r.found[rev]}
	}
}

func number(n int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(n, 10)}
}

// namesOf gives each name in a list of events once, and none if there is no list.
func namesOf(value types.AttributeValue) (names []types.AttributeValue, err error) {
	if value == nil {
		return nil, nil
	}
	list, ok := value.(*types.AttributeValueMemberL)
	if !ok {
		return nil, errors.New("the events in a change's log aren't a list")
	}
	had := map[string]bool{}
	for _, v := range list.Value {
		event, _ := v.(*types.AttributeValueMemberM)
		if event == nil {
			return nil, errors.New("an event in a change's log isn't a map")
		}
		name, _ := event.Value["name"].(*types.AttributeValueMemberS)
		if name == nil || name.Value == "" {
			return nil, errors.New("an event in a change's log has no name")
		}
		if !had[name.Value] {
			had[name.Value] = true
			names = append(names, rows.Text(name.Value))
		}
	}
	return names, nil
}

// textsIn gives the texts of a list, and none if there is no list.
func textsIn(value types.AttributeValue) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	list, ok := value.(*types.AttributeValueMemberL)
	if !ok {
		return nil, errors.New("the threads, labels or contacts in a change's log aren't a list")
	}
	texts := make([]string, len(list.Value))
	for i, v := range list.Value {
		text, ok := v.(*types.AttributeValueMemberS)
		if !ok || text.Value == "" {
			return nil, errors.New("a thread, label or contact in a change's log isn't an ID")
		}
		texts[i] = text.Value
	}
	return texts, nil
}
