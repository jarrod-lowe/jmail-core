package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit/committest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modify"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/queue"
)

const account = "a1"

// caller is a message's credentials, which reach only the rows of its account, as AWS would have it.
type caller struct {
	config aws.Config
	err    error
}

func (c caller) OneAccount(context.Context) (aws.Config, error) { return c.config, c.err }

// limited answers as the table does, and refuses what isn't only about rows of the account.
func limited(table *dynamotest.Table) dynamotest.Answer {
	return func(r dynamotest.Request) (int, string) {
		body, err := json.Marshal(r.Body)
		keys := strings.Count(string(body), `"PK":{"S":`) + strings.Count(string(body), `":pk":{"S":`)
		own := strings.Count(string(body), `"PK":{"S":"A#`+account+`#`) + strings.Count(string(body), `":pk":{"S":"A#`+account+`#`)
		if err != nil || keys == 0 || keys != own {
			return dynamotest.Denied()
		}
		return table.Answer(r)
	}
}

func newHandler(t *testing.T) (*Handler, *committest.Heard) {
	t.Helper()
	t.Setenv("MAIN_TABLE_NAME", threadstest.Table)
	t.Setenv("LIVE_HOST", "live.madeup.example")
	t.Setenv("LIVE_CHANNELS", "/made-up")
	h, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	heard := &committest.Heard{}
	h.listeners = func(aws.Config) commit.Listeners { return heard }
	return h, heard
}

func bodyOf(t *testing.T, text string) queue.Message[Job] {
	t.Helper()
	var j Job
	if err := json.Unmarshal([]byte(text), &j); err != nil {
		t.Fatal(err)
	}
	return queue.Message[Job]{Body: j}
}

func TestTheJobBringsThreadsBack(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := threadstest.NewOn(t, account, table)
	client := dynamodb.NewFromConfig(w.Config)
	change := func(key string, c modify.Change) lists.Thread {
		t.Helper()
		c.Arrived = 1
		results, err := modify.New(client, threadstest.Table, account, "u1", commit.Nobody).Do(t.Context(), key, []modify.Change{c})
		if err != nil {
			t.Fatal(err)
		}
		return *results[0].Thread
	}
	due, other := w.Store(contract.Content{}, nil).ThreadID, w.Store(contract.Content{}, nil).ThreadID
	until := func(at time.Time) *lists.Timer {
		timer, _ := lists.NewTimer(at, lists.ByYou, map[string]any{"next": rules.ID("now")}, time.Now())
		return timer
	}
	change("k1", modify.Change{Thread: due, Place: "day", Timer: until(time.Now().Add(-time.Second))})
	change("k2", modify.Change{Thread: other, Place: "day", Timer: until(time.Now().Add(time.Hour))})

	h, heard := newHandler(t)
	limits := caller{config: dynamotest.New(t, limited(table)).Config()}
	message := bodyOf(t, `{"task":"time-comes","account":"a1"}`)
	for range 2 { // the second finds nothing to do
		if err := h.Work(t.Context(), message, limits); err != nil {
			t.Fatal(err)
		}
	}
	heard.Expect(t, "the jobs", account+"/"+due)
	if got := change("k3", modify.Change{Thread: due}); got.Place != "now" || got.Timer != nil {
		t.Errorf("it is in %s, with the timer %v", got.Place, got.Timer)
	}
	if got := change("k4", modify.Change{Thread: other}); got.Place != "day" || got.Timer == nil {
		t.Errorf("one that isn't due is in %s, with the timer %v", got.Place, got.Timer)
	}
}

// Trying again won't help the first ones, so they end in the queue of messages that are set aside, with an alarm.
func TestAJobThatCanNotBeDone(t *testing.T) {
	h, heard := newHandler(t)
	denied := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() })
	for name, c := range map[string]struct {
		body   string
		caller caller
	}{
		"nothing":         {`{}`, caller{}},
		"no account":      {`{"task":"time-comes"}`, caller{}},
		"no task":         {`{"account":"secret"}`, caller{}},
		"another task":    {`{"task":"secret","account":"secret"}`, caller{}},
		"no credentials":  {`{"task":"time-comes","account":"secret"}`, caller{err: errors.New("made up")}},
		"another account": {`{"task":"time-comes","account":"secret"}`, caller{config: denied.Config()}},
	} {
		if err := h.Work(t.Context(), bodyOf(t, c.body), c.caller); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
	heard.Expect(t, "jobs that can't be done")
}

func TestItNeedsItsSettings(t *testing.T) {
	for _, missing := range []string{"MAIN_TABLE_NAME", "LIVE_HOST", "LIVE_CHANNELS"} {
		newHandler(t)
		t.Setenv(missing, "")
		if _, err := New(t.Context()); err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("without %s the error is %v", missing, err)
		}
	}
}
