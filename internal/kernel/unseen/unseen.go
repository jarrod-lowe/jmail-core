// Package unseen says which messages of a thread are unseen. The thread's row has their numbers, so marking a thread seen is
// one row, however many messages it has. "Read state" in DATA-MODEL.md describes it.
package unseen

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// The names in a thread's row. The first says whether all its messages are seen, and a row without it counts as one that is.
// The second says which are unseen: a list with the first and the last number of each range, one after the other. A thread
// that is seen has no second.
const (
	seen    = "seen"
	numbers = "unseenNumbers"
)

const (
	arrived = "arrived" // a message's number, in its row and in that of its place in the thread. See lists.Arrived
	lastIn  = "lastIn"  // in a thread's row, the position of the last message that came in
)

// Needs are the parts of a thread's row that Is needs.
var Needs = []string{seen, numbers, lastIn, arrived, "count"}

// Numbers are those of the unseen messages of a thread, as ranges in order, with a gap between each two.
type Numbers []Range

// Range is the numbers from one to another, both of them included.
type Range struct{ From, To int64 }

// Of reads them from a thread's row. An unseen thread from before step 5.6 doesn't say which, so it is the last message that
// came in.
func Of(thread rows.Item) Numbers {
	if !isUnseen(thread) {
		return nil // whatever an older version of core left there
	}
	if n := stored(thread); n != nil {
		return n
	}
	last := lists.Arrived(thread)
	return Numbers{{last, last}}
}

// IsOld says whether a thread is unseen and its row doesn't say which messages are.
func IsOld(thread rows.Item) bool { return isUnseen(thread) && stored(thread) == nil }

func isUnseen(thread rows.Item) bool {
	v, ok := thread[seen].(*types.AttributeValueMemberBOOL)
	return ok && !v.Value
}

func stored(thread rows.Item) (n Numbers) {
	list, ok := thread[numbers].(*types.AttributeValueMemberL)
	if !ok {
		return nil
	}
	for ends := range slices.Chunk(list.Value, 2) {
		if len(ends) == 2 {
			n = append(n, Range{number(ends[0]), number(ends[1])})
		}
	}
	return n
}

// Save puts them in a thread's row, and whether the thread is seen.
func (n Numbers) Save(thread rows.Item) {
	thread[seen] = &types.AttributeValueMemberBOOL{Value: len(n) == 0}
	delete(thread, numbers)
	if len(n) == 0 {
		return
	}
	ends := make([]types.AttributeValue, 0, 2*len(n))
	for _, r := range n {
		ends = append(ends, rows.Number(r.From), rows.Number(r.To))
	}
	thread[numbers] = &types.AttributeValueMemberL{Value: ends}
}

// Has says whether a number is one of them.
func (n Numbers) Has(number int64) bool {
	return slices.ContainsFunc(n, func(r Range) bool { return r.From <= number && number <= r.To })
}

// With gives them with one more, and leaves these as they are.
func (n Numbers) With(number int64) Numbers {
	joined, more := Range{number, number}, Numbers{}
	at := 0
	for _, r := range n {
		switch {
		case r.To < number-1:
			more = append(more, r)
			at = len(more)
		case r.From > number+1:
			more = append(more, r)
		default: // it has the number, or is next to it
			joined = Range{min(joined.From, r.From), max(joined.To, r.To)}
		}
	}
	return slices.Insert(more, at, joined)
}

// Without gives them less those from one to another, and leaves these as they are.
func (n Numbers) Without(from, to int64) (fewer Numbers) {
	if from > to {
		return n
	}
	for _, r := range n {
		if before := (Range{r.From, min(r.To, from-1)}); before.From <= before.To {
			fewer = append(fewer, before)
		}
		if after := (Range{max(r.From, to+1), r.To}); after.From <= after.To {
			fewer = append(fewer, after)
		}
	}
	return fewer
}

// MarkLast marks the last message that came in to a thread unseen. It gives the thread's row as it then is, and says whether
// that is a change. The change must have read the row, and must write it.
func MarkLast(ctx context.Context, tx *commit.Tx, account string, thread rows.Item) (after rows.Item, changes bool, err error) {
	was, last := Of(thread), lists.Arrived(thread)
	if LastIn(thread) == nil || was.Has(last) { // with nothing that came in, the thread can't be unseen
		return thread, false, nil
	}
	if err := Settle(ctx, tx, account, thread); err != nil {
		return nil, false, err
	}
	after = maps.Clone(thread)
	was.With(last).Save(after)
	return after, true, nil
}

// Number is the number of a message that is at this position in its thread. It is the one in its own row, or 0 if there is
// none, as for the account's own. Only if it is the last that came in to the thread, from before messages had numbers, is it
// that of the thread.
func Number(thread rows.Item, position string, own int64) int64 {
	if own == 0 && position == text(thread[lastIn]) {
		return lists.Arrived(thread)
	}
	return own
}

// Is says whether the message is unseen, as Number takes it. One that came since the thread's row was read counts as unseen.
func Is(thread rows.Item, position string, own int64) bool {
	n := Number(thread, position, own)
	return n > lists.Arrived(thread) || n > 0 && Of(thread).Has(n)
}

// Settle writes down the number of the last message that came in to a thread, if that is from before messages had numbers.
// It has to be done before another message comes in, or before the thread's row gets the number, as Number is right only
// until then. The change must have read the thread's row, which is this. For most threads it changes nothing.
func Settle(ctx context.Context, tx *commit.Tx, account string, thread rows.Item) error {
	last := LastIn(thread)
	if last == nil {
		return nil
	}
	if err := tx.Fetch(ctx, []rows.Item{last}); err != nil {
		return err
	}
	if member := tx.Fetched(last); member == nil || member[arrived] != nil {
		return nil
	}
	return Give(ctx, tx, account, thread, text(thread[lastIn]), lists.Arrived(thread))
}

// LastIn is the key of the row that Settle reads, for whoever reads several rows together. It is nil if nothing came in.
func LastIn(thread rows.Item) rows.Item {
	position := text(thread[lastIn])
	if position == "" {
		return nil
	}
	return member(thread, position)
}

func member(thread rows.Item, position string) rows.Item {
	return rows.Item{rows.PK: thread[rows.PK], rows.SK: rows.Text(rows.InThread + position)}
}

// Give gives a message from before messages had numbers its number, in its row and in that of its place in the thread. The
// change must write the thread's row too.
func Give(ctx context.Context, tx *commit.Tx, account string, thread rows.Item, position string, number int64) error {
	_, id, _ := strings.Cut(position, "#")
	key := rows.MessageKey(account, id)
	message, err := tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
	if err != nil {
		return err
	}
	if message != nil {
		message[arrived] = rows.Number(number)
		tx.Put(message)
	}
	place := member(thread, position)
	place[arrived] = rows.Number(number)
	tx.PutUnread(place) // whatever gives it a number writes the thread's row
	return nil
}

func number(value types.AttributeValue) int64 {
	if v, ok := value.(*types.AttributeValueMemberN); ok {
		n, _ := strconv.ParseInt(v.Value, 10, 64) // core wrote it
		return n
	}
	return 0
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}
