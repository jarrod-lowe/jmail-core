package modify

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/unseen"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// ErrNotFound is the error if there is no such thread, or if a message isn't there or isn't in it.
var ErrNotFound = errors.New("there is no such thread, or a message isn't in it")

// OwnError is the error for messages that didn't come in, as those of the account's own are always seen.
type OwnError struct{ Messages []int } // where they are in the request

func (e *OwnError) Error() string { return "some of the messages didn't come in" }

// MarkMessages marks these messages of a thread seen or unseen, each named once, and leaves the others alone. It is all one
// change, and gives the thread as it then is. The key is as in Do, so a repeat changes nothing. It fails with
// repeats.ErrKeyUsed, ErrNotFound, an OwnError or commit.ErrConflict, and then nothing is saved.
func (m *Modifier) MarkMessages(ctx context.Context, key, thread string, messages []string, seen bool) (lists.Thread, error) {
	request, err := repeats.Hash(struct {
		Call, Thread string // the call too, as a key is for all the calls of an account
		Messages     []string
		Seen         bool
	}{"messages:modify", thread, messages, seen})
	if err != nil {
		return lists.Thread{}, err
	}
	var shown lists.Thread
	err = commit.New(m.client, m.table, m.account, m.listeners).Do(ctx, func(ctx context.Context, tx *commit.Tx) error {
		a := attempt{Modifier: m, tx: tx}
		row, err := a.markMessages(ctx, key, request, thread, messages, seen)
		if err != nil {
			return err
		}
		shown, err = lists.Show(m.account, row)
		return err
	})
	return shown, err
}

// markMessages is one attempt at that. It gives the thread's row as it then is.
func (a *attempt) markMessages(ctx context.Context, key string, request []byte, id string, messages []string, seen bool) (rows.Item, error) {
	before, err := a.get(ctx, rows.RequestKey(a.account, key))
	if err != nil {
		return nil, err
	}
	repeat, err := repeats.Is(before, request, a.now())
	if err != nil {
		return nil, err
	}
	thread, err := a.get(ctx, rows.ThreadKey(a.account, id))
	if err != nil {
		return nil, err
	}
	if thread == nil {
		return nil, ErrNotFound
	}
	if repeat {
		return thread, nil
	}
	after := thread
	var changed []types.AttributeValue
	a.tx.Put(repeats.Row(a.account, key, request, a.now())) // as in piece, even if nothing changes
	fits, err := a.tx.Try(func() (err error) {
		after, changed, err = a.markThese(ctx, id, thread, messages, seen)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !fits {
		// Only those from before step 5.4 need rows of their own, and about 35 of them fit.
		return nil, errors.New("too many messages from before messages had numbers, for one change")
	}
	a.tx.Log(a.log(changed, a.threads))
	return after, nil
}

// markThese marks the messages. It gives the thread's row as it then is, and the IDs of the messages that changed.
func (a *attempt) markThese(
	ctx context.Context, id string, thread rows.Item, messages []string, seen bool,
) (after rows.Item, changed []types.AttributeValue, err error) {
	keys := make([]rows.Item, len(messages))
	for i, message := range messages {
		keys[i] = rows.MessageKey(a.account, message)
	}
	if last := unseen.LastIn(thread); last != nil && !seen {
		keys = append(keys, last) // for numbered
	}
	// Their rows aren't checked when the change is saved: nothing changes what this reads of them without the thread's row.
	if err := a.tx.Fetch(ctx, keys); err != nil {
		return nil, nil, err
	}
	now := unseen.Of(thread)
	var own []int
	var old []string // the positions of those that have to get a number
	for i, message := range messages {
		row := a.tx.Fetched(keys[i])
		if row == nil || text(row["thread"]) != id {
			return nil, nil, ErrNotFound
		}
		if text(row["direction"]) != string(contract.DirectionIn) {
			own = append(own, i)
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, text(row["sortAt"]))
		if err != nil {
			return nil, nil, errors.New("a message's row has no time")
		}
		position := rows.Position(at, message)
		number := unseen.Number(thread, position, number(row[arrived]))
		switch {
		case now.Has(number) != seen:
			continue // it is so already
		case seen:
			now = now.Without(number, number)
		case number == 0:
			old = append(old, position)
		default:
			now = now.With(number)
		}
		changed = append(changed, rows.Text(message))
	}
	if own != nil {
		return nil, nil, &OwnError{own}
	}
	if changed == nil {
		return thread, nil, nil
	}
	if !seen {
		if now, err = a.numbered(ctx, id, thread, old, now); err != nil {
			return nil, nil, err
		}
	}
	after = maps.Clone(thread)
	now.Save(after)
	if err := a.save(id, thread, after); err != nil {
		return nil, nil, err
	}
	return after, changed, nil
}

// numbered gives numbers to messages from before step 5.4, which are at these positions, and gives the unseen ones with
// those. A thread's numbers began after its count, so there are enough lower ones for all that it had. Each gets the lowest
// that no message has, the oldest first. Its position among those with no number wouldn't do, as that changes once one of
// them has a number.
func (a *attempt) numbered(ctx context.Context, id string, thread rows.Item, old []string, now unseen.Numbers) (unseen.Numbers, error) {
	if err := unseen.Settle(ctx, a.tx, a.account, thread); err != nil || old == nil {
		return now, err
	}
	members, err := a.members(ctx, id)
	if err != nil {
		return nil, err
	}
	taken := map[int64]bool{}
	for _, m := range members {
		taken[m.number] = true
	}
	slices.Sort(old)
	next := int64(0)
	for _, position := range old {
		for next++; taken[next]; next++ {
		}
		if err := unseen.Give(ctx, a.tx, a.account, thread, position, next); err != nil {
			return nil, fmt.Errorf("number an old message: %w", err)
		}
		now = now.With(next)
	}
	return now, nil
}
