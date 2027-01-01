// Package timers brings threads back: it runs an account's rules for each thread whose timer has come. "When its time comes" in
// RULES.md describes it. What the rules do is up to them, and the package intake carries it out.
//
// Its errors never have anything of a message in them, so they can be logged.
package timers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // Lambda may not have the time zones

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	// A day starts at this hour there, for every account so far. "When a day starts" in ORGANISING.md says why.
	zone   = "Pacific/Auckland"
	starts = 7
	// enough is the time that there must be left to start on another thread. One has a transaction, which may have to start
	// again a few times, and the queue needs some after an error.
	enough = 10 * time.Second
	// atOnce is how many timers are read together.
	atOnce = 100
)

// ErrUnfinished is the error when the time was nearly up. Those threads that are done have no timer any more, so to do it again
// does the rest.
var ErrUnfinished = errors.New("there was no time for all the threads")

// Timers are those of the threads of one account.
type Timers struct {
	client         *dynamodb.Client
	table, account string
	listeners      commit.Listeners
	now            func() time.Time
	home           *time.Location
	atOnce         int32
}

// New makes them. The client's credentials are what limit it to the account. The listeners hear which threads changed.
func New(client *dynamodb.Client, table, account string, listeners commit.Listeners) (*Timers, error) {
	home, err := time.LoadLocation(zone)
	if err != nil {
		return nil, fmt.Errorf("the time zone: %w", err)
	}
	return &Timers{client: client, table: table, account: account, listeners: listeners, now: time.Now, home: home, atOnce: atOnce}, nil
}

// Come runs the account's rules for each thread whose day has come, or came while nothing looked, the oldest day first. Each
// thread is a change of its own, which also removes its timer. It says how many threads it did.
//
// After an error some threads still have their timers, and Come can be called again. One that fails doesn't stop the others.
func (t *Timers) Come(ctx context.Context) (done int, err error) {
	last, failed := t.lastDay(), 0
	var first error
	unfinished := func() error {
		if first == nil {
			return nil
		}
		return fmt.Errorf("%d of the threads whose time has come failed, and the first because: %w", failed, first)
	}
	pages := dynamodb.NewQueryPaginator(t.client, &dynamodb.QueryInput{
		TableName:              &t.table,
		KeyConditionExpression: aws.String(rows.PK + " = :pk AND " + rows.SK + " BETWEEN :from AND :to"),
		ExpressionAttributeValues: rows.Item{
			":pk": rows.Text(rows.DuePartition(t.account)), ":from": rows.Text(rows.DueDay),
			":to": rows.Text(rows.DueDay + last + "#~"), // ~ is after all that an ID has
		},
		ConsistentRead: aws.Bool(true), Limit: aws.Int32(t.atOnce),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return done, errors.Join(fmt.Errorf("read which threads are due: %w", err), unfinished())
		}
		for _, row := range page.Items {
			if end, ok := ctx.Deadline(); ok && time.Until(end) < enough {
				return done, errors.Join(ErrUnfinished, unfinished())
			}
			_, thread, _ := strings.Cut(strings.TrimPrefix(text(row[rows.SK]), rows.DueDay), "#")
			came, err := t.one(ctx, thread, last)
			switch {
			case err != nil:
				if failed++; first == nil {
					first = err
				}
			case came:
				done++
			}
		}
	}
	return done, unfinished()
}

// lastDay is the last day that has started, such as 2027-01-08. It goes by what the clock says there, as a day on which the
// clocks change has other hours between midnight and its start.
func (t *Timers) lastDay() string {
	now := t.now().In(t.home)
	year, month, day := now.Date()
	if now.Hour() < starts {
		day--
	}
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
}

// one runs the rules for a thread, and says whether it did. It doesn't if the thread has no timer any more, or one for a later
// day, as somebody was faster.
func (t *Timers) one(ctx context.Context, thread, last string) (came bool, err error) {
	err = commit.New(t.client, t.table, t.account, t.listeners).Do(ctx, func(ctx context.Context, tx *commit.Tx) error {
		came = false
		key := rows.ThreadKey(t.account, thread)
		before, err := tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
		if err != nil {
			return err
		}
		if timer := lists.TimerOf(before); timer == nil || timer.Day > last {
			return nil
		}
		own, err := ownrules.Running(ctx, tx, t.client, t.table, t.account, ownrules.TimeComes)
		if err != nil {
			return err
		}
		now := t.now()
		after, err := intake.AtItsTime(ctx, tx, own, t.account, thread, before, now)
		if err != nil {
			return err
		}
		after[rows.Rev] = rows.Text(tx.Rev()) // as Put writes it, for the rows of the lists
		tx.Put(after)
		if err := lists.Update(tx, t.account, thread, before, after); err != nil {
			return err
		}
		// It has IDs only, as it goes to others.
		none := &types.AttributeValueMemberL{Value: []types.AttributeValue{}}
		tx.Log(rows.Item{
			"at": rows.Number(now.UnixMilli()), "who": rows.Text("core#" + ownrules.TimeComes),
			"threads":  &types.AttributeValueMemberL{Value: []types.AttributeValue{rows.Text(thread)}},
			"messages": none, "events": none,
		})
		came = true
		return nil
	})
	return came && err == nil, err
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}
