package commit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const tableName = "made-up"

// quick is for a client that repeats a request as the SDK does, but hardly waits before.
func quick(config aws.Config) aws.Config {
	config.RetryMaxAttempts = 0
	config.Retryer = func() aws.Retryer {
		return retry.NewStandard(func(o *retry.StandardOptions) {
			o.MaxAttempts = 5
			o.Backoff = retry.BackoffDelayerFunc(func(int, error) (time.Duration, error) { return time.Millisecond, nil })
		})
	}
	return config
}

// committer makes one that notes its waits and doesn't wait.
func committer(server *dynamotest.Server) (c *Committer, waits *[]int) {
	c = New(dynamodb.NewFromConfig(quick(server.Config())), tableName, "a1", Nobody)
	waits = &[]int{}
	c.wait = func(_ context.Context, restart int) error {
		*waits = append(*waits, restart)
		return nil
	}
	return c, waits
}

func item(pk, sk string, more ...string) rows.Item {
	i := rows.Item{rows.PK: rows.Text(pk), rows.SK: rows.Text(sk)}
	for n := 0; n < len(more); n += 2 {
		i[more[n]] = rows.Text(more[n+1])
	}
	return i
}

func str(i rows.Item, name string) string {
	s, _ := i[name].(*types.AttributeValueMemberS)
	if s == nil {
		return ""
	}
	return s.Value
}

func num(i rows.Item, name string) string {
	n, _ := i[name].(*types.AttributeValueMemberN)
	if n == nil {
		return ""
	}
	return n.Value
}

// scan reads every row, by its two keys.
func scan(t *testing.T, client *dynamodb.Client, table string) map[key]rows.Item {
	t.Helper()
	all := map[key]rows.Item{}
	pages := dynamodb.NewScanPaginator(client, &dynamodb.ScanInput{TableName: &table, ConsistentRead: aws.Bool(true)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range page.Items {
			all[key{str(i, rows.PK), str(i, rows.SK)}] = i
		}
	}
	return all
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func do(t *testing.T, c *Committer, decide func(*Tx)) {
	t.Helper()
	must(t, c.Do(t.Context(), func(_ context.Context, tx *Tx) error { decide(tx); return nil }))
}

func get(t *testing.T, tx *Tx, pk, sk string) rows.Item {
	t.Helper()
	i, err := tx.Get(t.Context(), pk, sk)
	must(t, err)
	return i
}

func TestWritesGoThroughTogether(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	c, _ := committer(table.Server)
	do(t, c, func(tx *Tx) {
		for _, sk := range []string{"changed", "removed", "removed-unread"} {
			tx.PutUnread(item("P", sk, "is", "old"))
		}
		tx.Log(nil)
	})

	var stamp string
	mine := item("P", "changed", "is", "new")
	do(t, c, func(tx *Tx) {
		stamp = tx.Rev()
		if get(t, tx, "P", "new") != nil {
			t.Error("a row that isn't there was found")
		}
		get(t, tx, "P", "changed")
		get(t, tx, "P", "removed")
		tx.Put(mine)
		tx.Put(item("P", "new"))
		tx.Delete("P", "removed")
		tx.DeleteUnread("P", "removed-unread")
		tx.PutUnread(item("P", "unread"))
		tx.Add("P", "month", map[string]int64{"total": 2, "unseen": 1})
		tx.Add("P", "month", map[string]int64{"total": 3})
		tx.Log(rows.Item{"event": rows.Text("tested")})
	})
	if len(mine) != 3 {
		t.Error("the caller's own item was changed")
	}

	all := scan(t, dynamodb.NewFromConfig(table.Config()), tableName)
	logs := 0
	for k, i := range all {
		if k.pk == "A#a1#LOG" {
			logs++
			if str(i, "event") == "tested" {
				checkLog(t, i)
				if i["eventNames"] != nil {
					t.Error("a change with no events names some")
				}
			}
			continue
		}
		if str(i, "rev") != stamp {
			t.Errorf("%v has another rev", k)
		}
	}
	if logs != 2 || len(all) != logs+4 {
		t.Errorf("there are %d rows, %d of them logs", len(all), logs)
	}
	if str(all[key{"P", "changed"}], "is") != "new" {
		t.Error("the row wasn't changed")
	}
	if month := all[key{"P", "month"}]; num(month, "total") != "5" || num(month, "unseen") != "1" {
		t.Errorf("the month is %v", month)
	}
}

func checkLog(t *testing.T, i rows.Item) {
	t.Helper()
	expires, err := strconv.ParseInt(num(i, rows.TTL), 10, 64)
	must(t, err)
	if left := time.Until(time.Unix(expires, 0)); left < 29*24*time.Hour || left > 30*24*time.Hour {
		t.Errorf("the log row is kept for %v", left)
	}
	if str(i, "account") != "a1" || str(i, "commit") == "" || str(i, "commit") != str(i, rows.SK) {
		t.Error("the log row doesn't say which change it is, or of which account")
	}
}

func eventList(names ...string) types.AttributeValue {
	list := &types.AttributeValueMemberL{Value: []types.AttributeValue{}}
	for _, name := range names {
		list.Value = append(list.Value, &types.AttributeValueMemberM{Value: rows.Item{"name": rows.Text(name)}})
	}
	return list
}

// The filter of the table's events can't look into the list of events, so their names are in a list of their own. Whoever
// makes a change can't get those fields wrong.
func TestTheLogNamesItsEvents(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	c, _ := committer(table.Server)
	do(t, c, func(tx *Tx) {
		tx.Log(rows.Item{"events": eventList("b", "a", "b"), "eventNames": rows.Text("x"), "account": rows.Text("x"), "commit": rows.Text("x")})
	})
	do(t, c, func(tx *Tx) { tx.Log(rows.Item{"events": eventList(), "is": rows.Text("without")}) })
	for _, i := range scan(t, dynamodb.NewFromConfig(table.Config()), tableName) {
		checkLog(t, i)
		got, err := textsIn(i["eventNames"])
		must(t, err)
		if want := []string{"b", "a"}; str(i, "is") == "" && !slices.Equal(got, want) {
			t.Errorf("the names are %v", got)
		} else if str(i, "is") != "" && i["eventNames"] != nil {
			t.Error("a change with no events names some")
		}
	}
}

// What was read and not written is checked too, and the change starts again if it is another by then.
func TestStartsAgainWhenARowItReadHasChanged(t *testing.T) {
	for name, before := range map[string]rows.Item{"found": item("P", "read", "is", "old"), "absent": nil} {
		for _, use := range []string{"check", "put", "delete", "add"} {
			t.Run(name+" "+use, func(t *testing.T) {
				table := dynamotest.NewTable(t, dynamotest.Faults{})
				c, waits := committer(table.Server)
				if before != nil {
					do(t, c, func(tx *Tx) { tx.PutUnread(before); tx.Log(nil) })
				}
				var saw, stamps []string
				do(t, c, func(tx *Tx) {
					saw = append(saw, str(get(t, tx, "P", "read"), "is"))
					stamps = append(stamps, tx.Rev())
					if len(saw) == 1 {
						do(t, c, func(tx *Tx) { tx.PutUnread(item("P", "read", "is", "new")); tx.Log(nil) })
					}
					switch use {
					case "check":
						tx.PutUnread(item("P", "other"))
					case "put":
						tx.Put(item("P", "read"))
					case "delete":
						tx.Delete("P", "read")
					case "add":
						tx.Add("P", "read", map[string]int64{"n": 1})
					}
					tx.Log(nil)
				})
				if len(saw) != 2 || saw[1] != "new" || len(*waits) != 1 {
					t.Errorf("it saw %q, and waited %d times", saw, len(*waits))
				}
				if len(stamps) == 2 && stamps[0] == stamps[1] {
					t.Error("two attempts have the same rev")
				}
			})
		}
	}
}

func TestSecondGetGivesTheFirstAnswer(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	c, _ := committer(table.Server)
	do(t, c, func(tx *Tx) {
		for range 2 {
			i := get(t, tx, "P", "absent")
			if i != nil {
				t.Error("found")
			}
			tx.Put(item("P", "absent"))
		}
		tx.Log(nil)
	})
	do(t, c, func(tx *Tx) {
		get(t, tx, "P", "absent")["rev"] = rows.Text("spoiled by the caller")
		if str(get(t, tx, "P", "absent"), "rev") == "spoiled by the caller" {
			t.Error("the caller changed what was read")
		}
		tx.Delete("P", "absent")
		tx.Log(nil)
	})
	if got := len(table.Requests()); got != 4 {
		t.Errorf("there were %d requests, not two reads and two writes", got)
	}
}

func TestNothingWrittenSendsNothing(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	c, _ := committer(table.Server)
	do(t, c, func(tx *Tx) { get(t, tx, "P", "read") })
	if got := table.Requests(); len(got) != 1 || got[0].Operation != "GetItem" {
		t.Errorf("it sent %v", got)
	}
}

func TestMistakesSaveNothing(t *testing.T) {
	for name, decide := range map[string]func(*Tx){
		"put without a read":    func(tx *Tx) { tx.Put(item("P", "x")); tx.Log(nil) },
		"delete without a read": func(tx *Tx) { tx.Delete("P", "x"); tx.Log(nil) },
		"no log":                func(tx *Tx) { tx.PutUnread(item("P", "x")) },
		"two logs":              func(tx *Tx) { tx.Log(nil); tx.Log(nil) },
		"add and put":           func(tx *Tx) { tx.Add("P", "x", map[string]int64{"n": 1}); tx.PutUnread(item("P", "x")); tx.Log(nil) },
		"delete and add":        func(tx *Tx) { tx.DeleteUnread("P", "x"); tx.Add("P", "x", map[string]int64{"n": 1}); tx.Log(nil) },
		"add nothing":           func(tx *Tx) { tx.Add("P", "x", nil); tx.Log(nil) },
		"events not in a list":  func(tx *Tx) { tx.Log(rows.Item{"events": rows.Text("a")}) },
		"an event with no name": func(tx *Tx) { tx.Log(rows.Item{"events": eventList("")}) },
		"no key":                func(tx *Tx) { tx.PutUnread(rows.Item{rows.PK: rows.Text("P")}); tx.Log(nil) },
	} {
		t.Run(name, func(t *testing.T) {
			table := dynamotest.NewTable(t, dynamotest.Faults{})
			c, _ := committer(table.Server)
			err := c.Do(t.Context(), func(_ context.Context, tx *Tx) error { decide(tx); return nil })
			if err == nil || errors.Is(err, ErrConflict) {
				t.Errorf("the error is %v", err)
			}
			if got := table.Requests(); len(got) != 0 {
				t.Errorf("it sent %v", got)
			}
		})
	}
}

// Carrying on after a read that failed saves nothing, as nobody knows what the change relies on.
func TestFailedReadSavesNothing(t *testing.T) {
	for name, answer := range map[string]dynamotest.Answer{
		"denied": func(dynamotest.Request) (int, string) { return dynamotest.Denied() },
		"no rev": func(dynamotest.Request) (int, string) {
			return http.StatusOK, `{"Item":{"PK":{"S":"P"},"SK":{"S":"secret"}}}`
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := dynamotest.New(t, answer)
			c, _ := committer(server)
			err := c.Do(t.Context(), func(ctx context.Context, tx *Tx) error {
				if _, err := tx.Get(ctx, "P", "secret"); err == nil {
					t.Error("the read gave no error")
				}
				tx.PutUnread(item("P", "other"))
				tx.Log(nil)
				return nil
			})
			if err == nil || strings.Contains(err.Error(), "secret") {
				t.Errorf("the error is %v", err)
			}
			if len(server.Requests()) != 1 {
				t.Error("it sent a write")
			}
		})
	}
}

func TestDecidesErrorIsPassedOn(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	c, _ := committer(table.Server)
	want := errors.New("no such thread")
	err := c.Do(t.Context(), func(_ context.Context, tx *Tx) error { tx.Log(nil); return want })
	if !errors.Is(err, want) || len(table.Requests()) != 0 {
		t.Errorf("the error is %v, after %d requests", err, len(table.Requests()))
	}
}

func TestWhichRefusalsStartAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		reasons []string
		again   bool
	}{
		"condition":           {[]string{"None", "ConditionalCheckFailed"}, true},
		"another transaction": {[]string{"TransactionConflict", "ConditionalCheckFailed"}, true},
		"throttled":           {[]string{"ThrottlingError", "ProvisionedThroughputExceeded"}, true},
		"not valid":           {[]string{"ConditionalCheckFailed", "ValidationError"}, false},
		"no reason":           {[]string{"None"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Cancelled(tc.reasons...) })
			c, waits := committer(server)
			err := c.Do(t.Context(), func(_ context.Context, tx *Tx) error { tx.Log(nil); return nil })
			if err == nil || errors.Is(err, ErrConflict) != tc.again {
				t.Errorf("the error is %v", err)
			}
			want := []int{}
			if tc.again {
				want = []int{0, 1, 2, 3, 4, 5, 6, 7}
			}
			if !reflect.DeepEqual(*waits, want) || len(server.Requests()) != len(want)+1 {
				t.Errorf("it waited %v, and sent %d requests", *waits, len(server.Requests()))
			}
		})
	}
}

func TestOtherErrorsDontStartAgain(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() })
	c, _ := committer(server)
	err := c.Do(t.Context(), func(_ context.Context, tx *Tx) error { tx.Log(nil); return nil })
	if err == nil || errors.Is(err, ErrConflict) || len(server.Requests()) != 1 {
		t.Errorf("the error is %v, after %d requests", err, len(server.Requests()))
	}
}

// When a reply is lost, or DynamoDB is still busy with the first request, the SDK repeats that request
// with its token, and nothing is decided again.
func TestRepeatsWithTheSameToken(t *testing.T) {
	for name, first := range map[string]dynamotest.Answer{
		"lost": func(dynamotest.Request) (int, string) { return dynamotest.Lost, "" },
		"in progress": func(dynamotest.Request) (int, string) {
			return http.StatusBadRequest, `{"__type":"com.amazonaws.dynamodb.v20120810#TransactionInProgressException"}`
		},
	} {
		t.Run(name, func(t *testing.T) {
			requests := 0
			server := dynamotest.New(t, func(r dynamotest.Request) (int, string) {
				if requests++; requests == 1 {
					return first(r)
				}
				return http.StatusOK, `{}`
			})
			c, _ := committer(server)
			decided := 0
			do(t, c, func(tx *Tx) { decided++; tx.Log(nil) })
			got := server.Requests()
			if decided != 1 || len(got) != 2 {
				t.Fatalf("it decided %d times, and sent %d requests", decided, len(got))
			}
			a, _ := json.Marshal(got[0].Body)
			b, _ := json.Marshal(got[1].Body)
			if got[0].Body["ClientRequestToken"] == nil || string(a) != string(b) {
				t.Error("the second request isn't the first again")
			}
		})
	}
}

// If the reply is lost every time, the change may have been made, so it isn't made again.
func TestUnknownOutcomeIsNotDecidedAgain(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Lost, "" })
	c, _ := committer(server)
	decided := 0
	err := c.Do(t.Context(), func(_ context.Context, tx *Tx) error { decided++; tx.Log(nil); return nil })
	if err == nil || errors.Is(err, ErrConflict) || decided != 1 {
		t.Errorf("the error is %v, after deciding %d times", err, decided)
	}
}

func TestWaitStopsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) {
		return dynamotest.Cancelled("TransactionConflict")
	})
	c, _ := committer(server)
	c.wait = func(ctx context.Context, restart int) error {
		cancel()
		return wait(ctx, restart)
	}
	err := c.Do(ctx, func(_ context.Context, tx *Tx) error { tx.Log(nil); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the error is %v", err)
	}
}
