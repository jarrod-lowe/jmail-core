package lists

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

var newest = time.Date(2027, 1, 1, 0, 0, 0, 123e6, time.UTC)

// full is a thread's row with all that a list shows, and something that it doesn't.
func full(id string, at time.Time, unread bool, labels ...string) rows.Item {
	row := thread(unread, labels...)
	key := rows.ThreadKey("a1", id)
	row[rows.PK], row[rows.SK] = key[rows.PK], key[rows.SK]
	row["subject"], row["preview"] = rows.Text("About "+id), rows.Text("Hello")
	row["people"] = &types.AttributeValueMemberL{Value: []types.AttributeValue{
		&types.AttributeValueMemberM{Value: rows.Item{"kind": rows.Text("madeup"), "value": rows.Text("someone"), "name": rows.Text("Someone")}},
		&types.AttributeValueMemberM{Value: rows.Item{"kind": rows.Text("madeup"), "value": rows.Text("other")}},
	}}
	row["lastAt"], row["count"] = rows.Number(at.UnixMilli()), rows.Number(2)
	row["types"] = &types.AttributeValueMemberM{Value: rows.Item{"madeup": rows.Number(2)}}
	row["contentRev"] = rows.Text("not shown")
	return row
}

// store saves a thread as a commit does, and gives its rev.
func store(t *testing.T, client *dynamodb.Client, id string, row rows.Item) string {
	t.Helper()
	rev := ""
	err := commit.New(client, "main", "a1", commit.Nobody).Do(t.Context(), func(ctx context.Context, tx *commit.Tx) error {
		key := rows.ThreadKey("a1", id)
		before, err := tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
		if err != nil {
			return err
		}
		rev = tx.Rev()
		tx.Put(row)
		tx.Log(rows.Item{})
		return Update(tx, "a1", id, before, row)
	})
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

func ids(page Page) string {
	var all []string
	for _, thread := range page.Threads {
		all = append(all, thread.ID)
	}
	return strings.Join(all, " ")
}

func TestNewest(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	client := dynamodb.NewFromConfig(table.Config())
	store(t, client, "old", full("old", newest.Add(-time.Hour), false, labels.Inbox))
	store(t, client, "bin", full("bin", newest.Add(time.Hour), true, labels.Trash))
	rev := store(t, client, "new", full("new", newest, true, labels.Inbox, "l1"))

	for list, want := range map[string]string{labels.Inbox: "new old", labels.All: "new old", labels.Unread: "new", labels.Trash: "bin", "none": ""} {
		page, err := Newest(t.Context(), client, "main", "a1", list)
		if err != nil {
			t.Fatal(err)
		}
		if ids(page) != want || page.More {
			t.Errorf("%s has %q, and more is %v", list, ids(page), page.More)
		}
	}
	page, err := Newest(t.Context(), client, "main", "a1", labels.Inbox)
	if err != nil {
		t.Fatal(err)
	}
	want := Thread{
		ID: "new", Rev: rev, Subject: "About new", Preview: "Hello", Unread: true, LastAt: newest, Count: 2, Arrived: 2,
		People: []Person{{"madeup", "someone", "Someone"}, {"madeup", "other", ""}},
		Types:  map[string]int64{"madeup": 2}, Place: labels.Inbox,
		Labels: []Label{{ID: labels.Inbox, By: "core", At: time.UnixMilli(1).UTC()}, {ID: "l1", By: "core", At: time.UnixMilli(1).UTC()}},
	}
	if !reflect.DeepEqual(page.Threads[0], want) {
		t.Errorf("the thread is %+v", page.Threads[0])
	}
	if empty, err := Newest(t.Context(), client, "main", "a2", labels.Inbox); err != nil || len(empty.Threads) != 0 {
		t.Errorf("another account has %q: %v", ids(empty), err)
	}
}

func TestAPageHasFifty(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	client := dynamodb.NewFromConfig(table.Config())
	for n := range 51 {
		if n == 50 {
			if page, err := Newest(t.Context(), client, "main", "a1", labels.Inbox); err != nil || len(page.Threads) != 50 || page.More {
				t.Errorf("with 50, there are %d, and more is %v: %v", len(page.Threads), page.More, err)
			}
		}
		id := fmt.Sprintf("t%02d", n)
		store(t, client, id, full(id, newest.Add(time.Duration(n)*time.Second), false, labels.Inbox))
	}
	page, err := Newest(t.Context(), client, "main", "a1", labels.Inbox)
	if err != nil || len(page.Threads) != 50 || !page.More || page.Threads[0].ID != "t50" || page.Threads[49].ID != "t01" {
		t.Errorf("with 51, they are %q, and more is %v: %v", ids(page), page.More, err)
	}
}

// inOrder answers each request with the next answer.
func inOrder(t *testing.T, answers ...map[string]any) (*dynamodb.Client, *dynamotest.Server) {
	t.Helper()
	n := 0
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) {
		if n == len(answers) {
			t.Error("there is a request too many")
			return http.StatusInternalServerError, `{}`
		}
		body, err := json.Marshal(answers[n])
		if err != nil {
			t.Error(err)
		}
		n++
		return http.StatusOK, string(body)
	})
	return dynamodb.NewFromConfig(server.Config()), server
}

type wire = map[string]any

func listRow(id string, at time.Time) wire {
	key := rows.ThreadInList("a1", labels.Inbox, id, at)
	return wire{"PK": wire{"S": text(key[rows.PK])}, "SK": wire{"S": text(key[rows.SK])}}
}

func threadRow(id string, at time.Time, label string) wire {
	return wire{
		"PK": wire{"S": "A#a1#T#" + id}, "rev": wire{"S": "r"}, "lastAt": wire{"N": fmt.Sprint(at.UnixMilli())}, "count": wire{"N": "1"},
		"labels": wire{"M": wire{label: wire{"M": wire{}}}},
	}
}

// The list and the threads are read one after the other, so a thread can have changed between.
func TestThreadsThatChangeBetweenTheReads(t *testing.T) {
	before := newest.Add(-time.Hour)
	client, server := inOrder(t,
		wire{"Items": []wire{
			// The same thread twice, as a query can see both sides of a change.
			listRow("twice", newest), listRow("still", newest.Add(-time.Minute)), listRow("moved", before),
			listRow("gone", before), listRow("twice", before), listRow("again", before),
		}},
		wire{"Responses": wire{"main": []wire{
			threadRow("moved", before, "archive"), threadRow("still", newest.Add(-time.Minute), labels.Inbox), threadRow("twice", newest, labels.Inbox),
			threadRow("again", newest.Add(time.Minute), labels.Inbox),
		}}},
	)
	page, err := Newest(t.Context(), client, "main", "a1", labels.Inbox)
	if err != nil {
		t.Fatal(err)
	}
	if ids(page) != "again twice still" {
		t.Errorf("the threads are %q", ids(page))
	}
	keys := server.Requests()[1].Body["RequestItems"].(wire)["main"].(wire)["Keys"].([]any)
	if len(keys) != 5 {
		t.Errorf("it asks for %d threads, not each once", len(keys))
	}
}

func TestThreadsThatDynamoDBLeavesForLater(t *testing.T) {
	later := func(id string) wire {
		return wire{"main": wire{"ConsistentRead": true, "Keys": []wire{{"PK": wire{"S": "A#a1#T#" + id}, "SK": wire{"S": "META"}}}}}
	}
	list := wire{"Items": []wire{listRow("b", newest), listRow("a", newest)}}
	client, server := inOrder(t, list,
		wire{"Responses": wire{"main": []wire{threadRow("a", newest, labels.Inbox)}}, "UnprocessedKeys": later("b")},
		wire{"Responses": wire{"main": []wire{threadRow("b", newest, labels.Inbox)}}},
	)
	if page, err := Newest(t.Context(), client, "main", "a1", labels.Inbox); err != nil || ids(page) != "b a" {
		t.Errorf("the threads are %q: %v", ids(page), err)
	}
	if n := len(server.Requests()); n != 3 {
		t.Errorf("there are %d requests", n)
	}

	never := []map[string]any{list}
	for range 10 { // more than it tries
		never = append(never, wire{"Responses": wire{}, "UnprocessedKeys": later("b")})
	}
	client, _ = inOrder(t, never...)
	if _, err := Newest(t.Context(), client, "main", "a1", labels.Inbox); err == nil {
		t.Error("it gives a page with threads missing, and no error")
	}
}

func TestSum(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	client := dynamodb.NewFromConfig(table.Config())
	if got, err := Sum(t.Context(), client, "main", "a1", labels.Inbox); err != nil || got != (Totals{}) {
		t.Errorf("an account with no threads has %+v: %v", got, err)
	}
	store(t, client, "a", full("a", newest, true, labels.Inbox))
	store(t, client, "b", full("b", newest.AddDate(0, -1, 0), false, labels.Inbox))
	store(t, client, "c", full("c", newest.AddDate(-3, 0, 0), true, labels.Inbox))
	store(t, client, "d", full("d", newest, true, labels.Trash))
	if got, err := Sum(t.Context(), client, "main", "a1", labels.Inbox); err != nil || got != (Totals{Total: 3, Unread: 2}) {
		t.Errorf("the totals are %+v: %v", got, err)
	}
}

func TestSumOfManyMonths(t *testing.T) {
	month := func(total, unread string) wire { return wire{"total": wire{"N": total}, "unread": wire{"N": unread}} }
	client, server := inOrder(t,
		wire{"Items": []wire{month("2", "1")}, "LastEvaluatedKey": wire{"PK": wire{"S": "p"}, "SK": wire{"S": "2026-01"}}},
		wire{"Items": []wire{month("3", "0"), month("0", "0")}},
	)
	if got, err := Sum(t.Context(), client, "main", "a1", labels.Inbox); err != nil || got != (Totals{Total: 5, Unread: 1}) {
		t.Errorf("the totals are %+v: %v", got, err)
	}
	if server.Requests()[1].Body["ExclusiveStartKey"] == nil {
		t.Error("the second request starts again")
	}
}

func TestReadsThatFail(t *testing.T) {
	config := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() }).Config()
	client := dynamodb.NewFromConfig(config, func(o *dynamodb.Options) { o.Retryer = aws.NopRetryer{} })
	if _, err := Newest(t.Context(), client, "main", "a1", labels.Inbox); err == nil {
		t.Error("there is a page, and no error")
	}
	if _, err := Sum(t.Context(), client, "main", "a1", labels.Inbox); err == nil {
		t.Error("there are totals, and no error")
	}
}
