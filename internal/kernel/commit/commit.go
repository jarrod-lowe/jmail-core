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
//   - It doesn't tell clients that something changed. That comes with live updates.
//   - It doesn't count or split. DynamoDB refuses more than 100 rows, those only read included, or 4 MB.
package commit

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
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
	rev       = "rev"
	restarts  = 8
	firstWait = 25 * time.Millisecond // the most before the first restart. It doubles each time
	longest   = time.Second
	logKept   = 30 * 24 * time.Hour
)

// ErrConflict is the error when other changes got in the way every time. Nothing was saved.
var ErrConflict = errors.New("other changes kept getting in the way")

// Committer saves changes to one account.
type Committer struct {
	client  *dynamodb.Client
	table   string
	account string
	wait    func(ctx context.Context, restart int) error
}

// New makes a Committer. The client's credentials are what limit it to the account.
func New(client *dynamodb.Client, table, account string) *Committer {
	return &Committer{client: client, table: table, account: account, wait: wait}
}

// Do makes one change. It calls decide, which reads and says what to write, and then saves it all or
// none of it. It may call decide up to 9 times, so decide must do nothing else that lasts, and must
// start afresh each time. If decide writes nothing, nothing is saved.
//
// After an error other than ErrConflict, such as a lost connection, the change may have been saved.
// Do doesn't try again then, as the change could be made twice.
func (c *Committer) Do(ctx context.Context, decide func(context.Context, *Tx) error) error {
	for restart := 0; ; restart++ {
		tx := &Tx{c: c, rev: rand.Text(), rows: map[key]*row{}}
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
	c      *Committer
	rev    string
	rows   map[key]*row
	order  []key
	logged bool
	err    error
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
		return maps.Clone(r.found), nil
	}
	reply, err := tx.c.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      &tx.c.table,
		Key:            rows.Item{rows.PK: text(pk), rows.SK: text(sk)},
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return nil, tx.fail(fmt.Errorf("read a row for a change: %w", err))
	}
	if len(reply.Item) > 0 {
		if _, ok := reply.Item[rev].(*types.AttributeValueMemberS); !ok {
			return nil, tx.fail(errors.New("a row has no rev, so a change can't rely on it"))
		}
		r.found = reply.Item
	}
	r.read = true
	return maps.Clone(r.found), nil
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

// Log says what the change did, in the row that feeds the events. Every change that writes needs exactly one.
func (tx *Tx) Log(fields rows.Item) {
	if tx.logged {
		_ = tx.fail(errors.New("a change is logged twice"))
	}
	tx.logged = true
	item := rows.Item{}
	maps.Copy(item, fields)
	maps.Copy(item, rows.LogKey(tx.c.account, uuid.NewV7().String()))
	item[rows.TTL] = number(time.Now().Add(logKept).Unix())
	tx.PutUnread(item)
}

func (tx *Tx) replace(item rows.Item, needsRead bool) {
	pk, ok1 := item[rows.PK].(*types.AttributeValueMemberS)
	sk, ok2 := item[rows.SK].(*types.AttributeValueMemberS)
	if !ok1 || !ok2 {
		_ = tx.fail(errors.New("a change writes a row that has no key"))
		return
	}
	r := tx.set(key{pk.Value, sk.Value}, put, needsRead)
	r.put = maps.Clone(item)
	r.put[rev] = text(tx.rev)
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
	where := rows.Item{rows.PK: text(k.pk), rows.SK: text(k.sk)}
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
		values[":rev"] = text(tx.rev)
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

func text(s string) types.AttributeValue { return &types.AttributeValueMemberS{Value: s} }

func number(n int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(n, 10)}
}
