package lists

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
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const pageSize = 50

// Page is some threads of a list, one after the other.
type Page struct {
	Threads []Thread
	More    bool   // the list has older ones
	Next    string // the cursor of the page with those, if there are more
}

// Thread is what a list shows of a thread.
type Thread struct {
	ID, Rev          string
	Subject, Preview string
	People           []Person
	SenderKind       contract.SenderKind // of its newest message that came in, and so is About
	About            *contract.About
	Unread           bool
	FirstAt, LastAt  time.Time // of its first message and its last. No FirstAt if its row doesn't say
	First, Last      string    // the IDs of those, or none if its row doesn't say
	Count            int64
	Types            map[string]int64 // how many messages of each type
	Arrived          int64            // the number of the last message that came in
	Place            string
	Labels           []Label // in the order of their IDs, its place among them
	Timer            *Timer  // nil if it has none
}

// Label is a label on a thread.
type Label struct {
	ID, By string // you, core, or the ID of a rule
	At     time.Time
	From   string // for a place, the one before it. A thread's first place has none
}

// Person is somebody in a thread. The name can be missing.
type Person struct{ Kind, Value, Name string }

// Shown are the parts of a thread's row that Show needs.
var Shown = []string{rows.PK, rows.Rev, "subject", "preview", "people", NewestIn, "unread", first, last, "lastAt", "count", "types", arrived, Labels, timer}

// first and last are, in a thread's row, the positions of its first message and its last.
const (
	first = "first"
	last  = "last"
)

// IDs gives which threads are in a list whose last message is from then on, the newest first. It may give the same one twice,
// if that changes at the time. If there are more than most, it gives one more than that, and so has to read only that many.
func IDs(ctx context.Context, client *dynamodb.Client, table, account, list string, since time.Time, most int) ([]string, error) {
	from := "0"
	if !since.IsZero() {
		from = strings.TrimSuffix(rows.Position(since, ""), "#") // which is before any of that time
	}
	var ids []string
	pages := dynamodb.NewQueryPaginator(client, &dynamodb.QueryInput{
		TableName:              &table,
		KeyConditionExpression: aws.String(rows.PK + " = :pk AND " + rows.SK + " BETWEEN :from AND :to"),
		ExpressionAttributeValues: rows.Item{
			":pk": rows.Text(rows.ListPartition(account, list)), ":from": rows.Text(from), ":to": rows.Text(":"), // after any digit
		},
		ScanIndexForward: aws.Bool(false),
		ConsistentRead:   aws.Bool(true),
		Limit:            aws.Int32(int32(most + 1)), //nolint:gosec // it is a small constant
	})
	for pages.HasMorePages() && len(ids) <= most {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("read which threads a list has: %w", err)
		}
		for _, item := range page.Items {
			_, id, _ := strings.Cut(text(item[rows.SK]), "#")
			ids = append(ids, id)
		}
	}
	return ids[:min(len(ids), most+1)], nil
}

// Read reads a page of a list: the first one, or with a cursor the one that it is for. It reads which threads those are,
// and then the threads. If one changes between the two, it is given as it is now, in its new position. It is left out if it
// isn't in the list any more, so a page can have fewer threads than it might, and the cursor goes by what the list had.
func Read(ctx context.Context, client *dynamodb.Client, table, account, list, before string) (Page, error) {
	condition, values := rows.PK+" = :pk", rows.Item{":pk": rows.Text(rows.ListPartition(account, list))}
	if before != "" {
		condition += " AND " + rows.SK + " < :before"
		values[":before"] = rows.Text(rows.FromCursor(before))
	}
	reply, err := client.Query(ctx, &dynamodb.QueryInput{
		TableName:                 &table,
		KeyConditionExpression:    &condition,
		ExpressionAttributeValues: values,
		ScanIndexForward:          aws.Bool(false),
		ConsistentRead:            aws.Bool(true),
		Limit:                     aws.Int32(pageSize + 1), // one more, to know whether there are more
	})
	if err != nil {
		return Page{}, fmt.Errorf("read a list: %w", err)
	}
	found := reply.Items[:min(len(reply.Items), pageSize)]
	page := Page{Threads: make([]Thread, 0, len(found)), More: len(reply.Items) > pageSize}
	if page.More {
		page.Next = rows.Cursor(text(found[pageSize-1][rows.SK]))
	}
	var ids []string
	var keys []rows.Item
	for _, item := range found {
		_, id, _ := strings.Cut(text(item[rows.SK]), "#")
		if !slices.Contains(ids, id) { // a query can see a thread both where it was and where it is now
			ids, keys = append(ids, id), append(keys, rows.ThreadKey(account, id))
		}
	}
	threads, err := rows.ReadBatch(ctx, client, table, keys, Shown)
	if err != nil {
		return Page{}, fmt.Errorf("a list's threads: %w", err)
	}
	for _, row := range threads {
		if !slices.Contains(of(row), list) {
			continue
		}
		thread, err := Show(account, row)
		if err != nil {
			return Page{}, err
		}
		page.Threads = append(page.Threads, thread)
	}
	slices.SortFunc(page.Threads, func(a, b Thread) int { // as the list's keys do, backwards
		return cmp.Or(b.LastAt.Compare(a.LastAt), cmp.Compare(b.ID, a.ID))
	})
	return page, nil
}

// ReadThread gives what a list shows of one thread, as it is now.
func ReadThread(ctx context.Context, client *dynamodb.Client, table, account, thread string) (Thread, error) {
	reply, err := client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &table, Key: rows.ThreadKey(account, thread), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return Thread{}, fmt.Errorf("read a thread: %w", err)
	}
	if reply.Item == nil {
		return Thread{}, errors.New("the thread isn't there")
	}
	return Show(account, reply.Item)
}

// Show gives what a list shows of a thread, from the parts of its row in Shown.
func Show(account string, row rows.Item) (Thread, error) {
	at, err := lastAt(row)
	if err != nil {
		return Thread{}, err
	}
	thread := Thread{
		ID:  strings.TrimPrefix(text(row[rows.PK]), rows.ThreadPartition(account, "")),
		Rev: text(row[rows.Rev]), Subject: text(row["subject"]), Preview: text(row["preview"]),
		Unread: unread(row) == 1, LastAt: at.UTC(), Count: number(row["count"]), Place: Place(row), Arrived: Arrived(row), Types: map[string]int64{},
		Timer: TimerOf(row),
	}
	if at, id, ok := strings.Cut(text(row[first]), "#"); ok {
		ms, err := strconv.ParseInt(at, 10, 64)
		if err != nil {
			return Thread{}, errors.New("the time of a thread's first message can't be read")
		}
		thread.FirstAt, thread.First = time.UnixMilli(ms).UTC(), id
	}
	_, thread.Last, _ = strings.Cut(text(row[last]), "#")
	thread.SenderKind, thread.About = Sender(row[NewestIn])
	people, _ := row["people"].(*types.AttributeValueMemberL)
	if people != nil {
		for _, value := range people.Value {
			if p, ok := value.(*types.AttributeValueMemberM); ok {
				thread.People = append(thread.People, Person{text(p.Value["kind"]), text(p.Value["value"]), text(p.Value["name"])})
			}
		}
	}
	counts, _ := row["types"].(*types.AttributeValueMemberM)
	if counts != nil {
		for name, count := range counts.Value {
			thread.Types[name] = number(count)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(on(row))) {
		if entry, ok := on(row)[id].(*types.AttributeValueMemberM); ok {
			thread.Labels = append(thread.Labels, Label{
				ID: id, By: text(entry.Value["by"]), At: time.UnixMilli(number(entry.Value["at"])).UTC(), From: text(entry.Value["from"]),
			})
		}
	}
	return thread, nil
}

// arrived is, in a thread's row, the number of the last message that came in.
const arrived = "arrived"

// Arrived is the number of the last message that came in to a thread. Each gets the next one as it joins the thread, so it
// says how much of the thread somebody has seen, whatever times the messages have. A thread from before step 5.4 has none.
// Its count will do for that, as the messages that it has then have no numbers.
func Arrived(thread rows.Item) int64 {
	if n := thread[arrived]; n != nil {
		return number(n)
	}
	return number(thread["count"])
}

// Totals are how many threads a list has.
type Totals struct{ Total, Unread int64 }

// Sum adds up all the months of a list.
func Sum(ctx context.Context, client *dynamodb.Client, table, account, list string) (Totals, error) {
	var totals Totals
	pages := dynamodb.NewQueryPaginator(client, &dynamodb.QueryInput{
		TableName:                 &table,
		KeyConditionExpression:    aws.String(rows.PK + " = :pk"),
		ExpressionAttributeValues: rows.Item{":pk": rows.Text(rows.MonthPartition(account, list))},
		ConsistentRead:            aws.Bool(true),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return Totals{}, fmt.Errorf("read a list's months: %w", err)
		}
		for _, month := range page.Items {
			totals.Total += number(month["total"])
			totals.Unread += number(month["unread"])
		}
	}
	return totals, nil
}

func number(value types.AttributeValue) int64 {
	if v, ok := value.(*types.AttributeValueMemberN); ok {
		if n, err := strconv.ParseInt(v.Value, 10, 64); err == nil {
			return n
		}
	}
	return 0
}
