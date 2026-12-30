package lists

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	pageSize   = 50
	batchTries = 5
	batchWait  = 20 * time.Millisecond // before the second try. It doubles each time
)

// Page is the newest threads of a list.
type Page struct {
	Threads []Thread
	More    bool // the list has older ones
}

// Thread is what a list shows of a thread.
type Thread struct {
	ID, Rev          string
	Subject, Preview string
	People           []Person
	Unread           bool
	LastAt           time.Time
	Count            int64
	Types            map[string]int64 // how many messages of each type
	Place            string
}

// Person is somebody in a thread. The name can be missing.
type Person struct{ Kind, Value, Name string }

// shown are the parts of a thread's row that Thread needs.
var shown = []string{rows.PK, rows.Rev, "subject", "preview", "people", "unread", "lastAt", "count", "types", Labels}

// Newest reads the first page of a list. It reads which threads those are, and then the threads. If one changes between
// the two, it is given as it is now, in its new position. It is left out if it isn't in the list any more, so a page can
// have fewer threads than it might.
func Newest(ctx context.Context, client *dynamodb.Client, table, account, list string) (Page, error) {
	reply, err := client.Query(ctx, &dynamodb.QueryInput{
		TableName:                 &table,
		KeyConditionExpression:    aws.String(rows.PK + " = :pk"),
		ExpressionAttributeValues: rows.Item{":pk": rows.Text(rows.ListPartition(account, list))},
		ScanIndexForward:          aws.Bool(false),
		ConsistentRead:            aws.Bool(true),
		Limit:                     aws.Int32(pageSize + 1), // one more, to know whether there are more
	})
	if err != nil {
		return Page{}, fmt.Errorf("read a list: %w", err)
	}
	found := reply.Items[:min(len(reply.Items), pageSize)]
	page := Page{Threads: make([]Thread, 0, len(found)), More: len(reply.Items) > pageSize}
	var ids []string
	for _, item := range found {
		_, id, _ := strings.Cut(text(item[rows.SK]), "#")
		if !slices.Contains(ids, id) { // a query can see a thread both where it was and where it is now
			ids = append(ids, id)
		}
	}
	threads, err := readThreads(ctx, client, table, account, ids)
	if err != nil {
		return Page{}, err
	}
	for _, row := range threads {
		if !slices.Contains(of(row), list) {
			continue
		}
		thread, err := show(account, row)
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

// readThreads reads the rows of up to 100 threads, in no order. One that isn't there is left out.
func readThreads(ctx context.Context, client *dynamodb.Client, table, account string, ids []string) ([]rows.Item, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	ask := types.KeysAndAttributes{ConsistentRead: aws.Bool(true), ExpressionAttributeNames: map[string]string{}}
	var parts []string
	for i, name := range shown { // some of the names are DynamoDB's own words
		part := "#n" + strconv.Itoa(i)
		ask.ExpressionAttributeNames[part] = name
		parts = append(parts, part)
	}
	ask.ProjectionExpression = aws.String(strings.Join(parts, ", "))
	for _, id := range ids {
		ask.Keys = append(ask.Keys, rows.ThreadKey(account, id))
	}
	var threads []rows.Item
	left := map[string]types.KeysAndAttributes{table: ask}
	for try := range batchTries {
		if try > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(batchWait << (try - 1)):
			}
		}
		reply, err := client.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{RequestItems: left})
		if err != nil {
			return nil, fmt.Errorf("read a list's threads: %w", err)
		}
		for _, found := range reply.Responses {
			threads = append(threads, found...)
		}
		if left = reply.UnprocessedKeys; len(left) == 0 {
			return threads, nil
		}
	}
	return nil, errors.New("read a list's threads: DynamoDB kept leaving some out")
}

func show(account string, row rows.Item) (Thread, error) {
	at, err := lastAt(row)
	if err != nil {
		return Thread{}, err
	}
	thread := Thread{
		ID:  strings.TrimPrefix(text(row[rows.PK]), rows.ThreadPartition(account, "")),
		Rev: text(row[rows.Rev]), Subject: text(row["subject"]), Preview: text(row["preview"]),
		Unread: unread(row) == 1, LastAt: at.UTC(), Count: number(row["count"]), Place: place(row), Types: map[string]int64{},
	}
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
	return thread, nil
}

// place is the label that is the thread's place. Step 5.2 has the others, and puts what a place is in core's data.
func place(thread rows.Item) string {
	for _, list := range of(thread) {
		if list == Inbox || list == Trash || list == Spam {
			return list
		}
	}
	return ""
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
