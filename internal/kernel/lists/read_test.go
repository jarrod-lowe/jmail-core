package lists

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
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

func TestRead(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	client := dynamodb.NewFromConfig(table.Config())
	store(t, client, "old", full("old", newest.Add(-time.Hour), false, labels.Inbox))
	store(t, client, "bin", full("bin", newest.Add(time.Hour), true, labels.Trash))
	row := full("new", newest, true, labels.Inbox, "l1")
	row["first"] = rows.Text(rows.Position(newest.Add(-time.Hour), "m1"))
	row["last"] = rows.Text(rows.Position(newest, "m2"))
	row[NewestIn] = &types.AttributeValueMemberM{Value: rows.Item{
		"last": rows.Text("1#a"), "senderKind": rows.Text("bulk"), "about": &types.AttributeValueMemberM{Value: rows.Item{
			"key": rows.Text("k"), "name": rows.Text("A thing"), "state": rows.Text("good"),
		}},
	}}
	rev := store(t, client, "new", row)

	for list, want := range map[string]string{labels.Inbox: "new old", labels.All: "new old", labels.Unread: "new", labels.Trash: "bin", "none": ""} {
		page, err := Read(t.Context(), client, "main", "a1", list, "")
		if err != nil {
			t.Fatal(err)
		}
		if ids(page) != want || page.More {
			t.Errorf("%s has %q, and more is %v", list, ids(page), page.More)
		}
	}
	page, err := Read(t.Context(), client, "main", "a1", labels.Inbox, "")
	if err != nil {
		t.Fatal(err)
	}
	want := Thread{
		ID: "new", Rev: rev, Subject: "About new", Preview: "Hello", Unread: true, FirstAt: newest.Add(-time.Hour), LastAt: newest, Count: 2, Arrived: 2,
		First: "m1", Last: "m2",
		People: []Person{{"madeup", "someone", "Someone"}, {"madeup", "other", ""}}, SenderKind: contract.SenderBulk,
		About: &contract.About{Key: "k", Name: "A thing", State: contract.StateGood},
		Types: map[string]int64{"madeup": 2}, Place: labels.Inbox,
		Labels: []Label{{ID: labels.Inbox, By: "core", At: time.UnixMilli(1).UTC()}, {ID: "l1", By: "core", At: time.UnixMilli(1).UTC()}},
	}
	if !reflect.DeepEqual(page.Threads[0], want) {
		t.Errorf("the thread is %+v", page.Threads[0])
	}
	if empty, err := Read(t.Context(), client, "main", "a2", labels.Inbox, ""); err != nil || len(empty.Threads) != 0 {
		t.Errorf("another account has %q: %v", ids(empty), err)
	}
}

func TestIDs(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())
	for i, id := range []string{"a", "b", "c", "d"} {
		store(t, client, id, full(id, newest.Add(time.Duration(i)*time.Second), false, labels.Inbox))
	}
	for name, c := range map[string]struct {
		since time.Time
		most  int
		want  string
	}{
		"all":      {time.Time{}, 4, "d c b a"},
		"too many": {time.Time{}, 2, "d c b"},
		"since":    {newest.Add(2 * time.Second), 4, "d c"},
		"later":    {newest.Add(time.Hour), 4, ""},
	} {
		if got, err := IDs(t.Context(), client, "main", "a1", labels.Inbox, c.since, c.most); err != nil || strings.Join(got, " ") != c.want {
			t.Errorf("%s: it gives %v, with the error %v", name, got, err)
		}
	}
}

func TestAPageHasFifty(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	client := dynamodb.NewFromConfig(table.Config())
	for n := range 51 {
		if n == 50 {
			if page, err := Read(t.Context(), client, "main", "a1", labels.Inbox, ""); err != nil || len(page.Threads) != 50 || page.More {
				t.Errorf("with 50, there are %d, and more is %v: %v", len(page.Threads), page.More, err)
			}
		}
		id := fmt.Sprintf("t%02d", n)
		store(t, client, id, full(id, newest.Add(time.Duration(n)*time.Second), false, labels.Inbox))
	}
	page, err := Read(t.Context(), client, "main", "a1", labels.Inbox, "")
	if err != nil || len(page.Threads) != 50 || !page.More || page.Threads[0].ID != "t50" || page.Threads[49].ID != "t01" {
		t.Errorf("with 51, they are %q, and more is %v: %v", ids(page), page.More, err)
	}
}

// fill puts threads in the inbox without a commit for each, some at the same moment, and gives them with the newest first.
func fill(t *testing.T, client *dynamodb.Client, count int) []string {
	t.Helper()
	all := make([]string, count)
	put := func(item rows.Item) {
		if _, err := client.PutItem(t.Context(), &dynamodb.PutItemInput{TableName: aws.String("main"), Item: item}); err != nil {
			t.Fatal(err)
		}
	}
	for n := range count {
		id, at := fmt.Sprintf("t%05d", n), newest.Add(time.Duration(n/7)*time.Millisecond)
		row := full(id, at, false, labels.Inbox)
		row[rows.Rev] = rows.Text("r")
		put(row)
		put(rows.ThreadInList("a1", labels.Inbox, id, at))
		all[count-1-n] = id
	}
	return all
}

// readAll reads a list to its end, and calls between after each page.
func readAll(t *testing.T, client *dynamodb.Client, between func(page int)) []string {
	t.Helper()
	var all []string
	before := ""
	for n := 0; n == 0 || before != ""; n++ {
		page, err := Read(t.Context(), client, "main", "a1", labels.Inbox, before)
		if err != nil {
			t.Fatal(err)
		}
		if page.More != (page.Next != "") {
			t.Fatalf("more is %v, and the cursor is %q", page.More, page.Next)
		}
		all = append(all, strings.Fields(ids(page))...)
		before = page.Next
		between(n)
	}
	return all
}

func TestReadToTheEnd(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())
	want := fill(t, client, 5000)
	pages := 0
	got := readAll(t, client, func(int) { pages++ })
	if !slices.Equal(got, want) || pages != 100 {
		t.Errorf("in %d pages it gives %d threads, or not each once and in order", pages, len(got))
	}
}

// Those that stay where they are come once each, whatever happens to the others meanwhile.
func TestReadToTheEndWhileThreadsMove(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())
	want := fill(t, client, 400)
	moved := map[string]bool{}
	got := readAll(t, client, func(page int) {
		// Of each page, the last goes to another place, as does the first of the one after the next. New mail comes in to the
		// one after that.
		last, later := (page+1)*50-1, (page+2)*50
		if later+1 >= len(want) {
			return
		}
		for _, id := range []string{want[last], want[later]} {
			moved[id] = true
			store(t, client, id, full(id, newest, false, "archive"))
		}
		moved[want[later+1]] = true
		store(t, client, want[later+1], full(want[later+1], newest.Add(time.Hour), true, labels.Inbox))
	})
	stayed := func(all []string) []string {
		return slices.DeleteFunc(slices.Clone(all), func(id string) bool { return moved[id] })
	}
	if len(moved) == 0 || !slices.Equal(stayed(got), stayed(want)) {
		t.Errorf("of %d threads that stayed, it gives %d, or not each once and in order", len(stayed(want)), len(stayed(got)))
	}
}

// A page can have none of its threads left, and there are still more after it.
func TestAPageWhoseThreadsHaveGone(t *testing.T) {
	var found []wire
	for n := range 51 {
		found = append(found, listRow(fmt.Sprintf("t%02d", 50-n), newest))
	}
	client, server := inOrder(t, wire{"Items": found}, wire{"Responses": wire{"main": []wire{}}}, wire{"Items": []wire{}})
	page, err := Read(t.Context(), client, "main", "a1", labels.Inbox, "")
	if err != nil || len(page.Threads) != 0 || !page.More {
		t.Fatalf("the page is %+v: %v", page, err)
	}
	if _, err := Read(t.Context(), client, "main", "a1", labels.Inbox, page.Next); err != nil {
		t.Fatal(err)
	}
	asked := server.Requests()[2].Body["ExpressionAttributeValues"].(wire)
	want := wire{":pk": wire{"S": "A#a1#L#inbox"}, ":before": found[49]["SK"]}
	if !reflect.DeepEqual(asked, want) {
		t.Errorf("it goes on with %v, not %v", asked, want)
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
	page, err := Read(t.Context(), client, "main", "a1", labels.Inbox, "")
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
	if page, err := Read(t.Context(), client, "main", "a1", labels.Inbox, ""); err != nil || ids(page) != "b a" {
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
	if _, err := Read(t.Context(), client, "main", "a1", labels.Inbox, ""); err == nil {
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
	if _, err := Read(t.Context(), client, "main", "a1", labels.Inbox, ""); err == nil {
		t.Error("there is a page, and no error")
	}
	if _, err := Sum(t.Context(), client, "main", "a1", labels.Inbox); err == nil {
		t.Error("there are totals, and no error")
	}
}
