package commit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// listening is Listeners from a function.
type listening func(ctx context.Context, account string, threads []string) error

func (l listening) Changed(ctx context.Context, account string, threads []string) error {
	return l(ctx, account, threads)
}

// naming is what Log gets for a change to these threads.
func naming(ids ...string) rows.Item {
	list := []types.AttributeValue{}
	for _, id := range ids {
		list = append(list, rows.Text(id))
	}
	return rows.Item{"threads": &types.AttributeValueMemberL{Value: list}}
}

func answersWith(t *testing.T, status int, body string) *dynamotest.Server {
	t.Helper()
	return dynamotest.New(t, func(dynamotest.Request) (int, string) { return status, body })
}

func TestTellsTheListenersOnceAfterItIsSaved(t *testing.T) {
	refused, saved := 0, false
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) {
		if refused < 2 {
			refused++
			return dynamotest.Cancelled("TransactionConflict")
		}
		saved = true
		return http.StatusOK, `{}`
	})
	c, _ := committer(server)
	var heard []string
	c.listeners = listening(func(_ context.Context, account string, threads []string) error {
		if !saved {
			t.Error("the listeners heard of a change before it was there")
		}
		heard = append(append(heard, account), threads...)
		return nil
	})
	try := 0
	do(t, c, func(tx *Tx) {
		try++
		tx.Log(naming("t"+strings.Repeat("x", try), "t0"))
	})
	if want := []string{"a1", "txxx", "t0"}; !slices.Equal(heard, want) {
		t.Errorf("the listeners heard %q, and not only what the last attempt says", heard)
	}
}

// A client shows the account's labels and contacts too, so it hears that they changed, though there is no thread to name.
func TestTellsOfLabelsAndContactsWithNoThreads(t *testing.T) {
	c, _ := committer(answersWith(t, http.StatusOK, `{}`))
	heard := 0
	c.listeners = listening(func(_ context.Context, _ string, threads []string) error {
		if heard++; len(threads) != 0 {
			t.Errorf("the listeners heard of the threads %q", threads)
		}
		return nil
	})
	do(t, c, func(tx *Tx) { tx.Log(rows.Item{"labels": naming("lb_1")["threads"]}) })
	do(t, c, func(tx *Tx) { tx.Log(rows.Item{"contacts": naming("ct_1")["threads"]}) })
	do(t, c, func(tx *Tx) { tx.Log(rows.Item{"labels": naming()["threads"], "contacts": naming()["threads"]}) })
	if heard != 2 {
		t.Errorf("the listeners heard %d times of a change to labels, one to contacts, and one to nothing", heard)
	}
}

// A change to a thread can make a label too, and a message that names threads says nothing of labels.
func TestTellsOfThreadsAndOfLabels(t *testing.T) {
	server := answersWith(t, http.StatusOK, `{}`)
	c, _ := committer(server)
	var heard []string
	c.listeners = listening(func(_ context.Context, _ string, threads []string) error {
		heard = append(heard, strings.Join(threads, ",")+".")
		return nil
	})
	do(t, c, func(tx *Tx) {
		tx.AlsoChanged("lb_1")
		for n := range 2 { // the second doesn't fit, so what it did doesn't count
			fits, err := tx.Try(func() error {
				if n == 1 {
					tx.AlsoChanged("lb_2")
					for i := range maxRows {
						tx.PutUnread(item("big", strconv.Itoa(i)))
					}
				}
				return nil
			})
			if err != nil || fits != (n == 0) {
				t.Errorf("part %d fits is %v, with the error %v", n, fits, err)
			}
		}
		tx.Log(naming("t1", "t2"))
	})
	if want := []string{"t1,t2.", "."}; !slices.Equal(heard, want) {
		t.Errorf("the listeners heard %q", heard)
	}
	sent, err := json.Marshal(server.Requests()[len(server.Requests())-1].Body)
	if err != nil || !strings.Contains(string(sent), `"labels":{"L":[{"S":"lb_1"}]}`) {
		t.Errorf("the log doesn't name the label, and only that: %s", sent)
	}

	err = c.Do(t.Context(), func(_ context.Context, tx *Tx) error { tx.Log(naming("t1")); tx.AlsoChanged("lb_1"); return nil })
	if err == nil {
		t.Error("a label that comes after the log isn't refused")
	}
}

func TestTellsNothing(t *testing.T) {
	lost := func(dynamotest.Request) (int, string) { return dynamotest.Lost, "" }
	fine := func(dynamotest.Request) (int, string) { return http.StatusOK, `{}` }
	for name, tc := range map[string]struct {
		answer dynamotest.Answer
		decide func(tx *Tx) error
	}{
		"nothing was written": {fine, func(*Tx) error { return nil }},
		"no thread changed":   {fine, func(tx *Tx) error { tx.Log(naming()); return nil }},
		"the log names none":  {fine, func(tx *Tx) error { tx.Log(nil); return nil }},
		"decide failed":       {fine, func(tx *Tx) error { tx.Log(naming("t1")); return errors.New("made up") }},
		"always a conflict": {
			func(dynamotest.Request) (int, string) { return dynamotest.Cancelled("TransactionConflict") },
			func(tx *Tx) error { tx.Log(naming("t1")); return nil },
		},
		"refused": {
			func(dynamotest.Request) (int, string) { return dynamotest.Denied() },
			func(tx *Tx) error { tx.Log(naming("t1")); return nil },
		},
		"nobody knows if it was saved": {lost, func(tx *Tx) error { tx.Log(naming("t1")); return nil }},
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := committer(dynamotest.New(t, tc.answer))
			c.listeners = listening(func(context.Context, string, []string) error {
				t.Error("the listeners heard of it")
				return nil
			})
			_ = c.Do(t.Context(), func(_ context.Context, tx *Tx) error { return tc.decide(tx) })
		})
	}
}

func TestALogWhoseThreadsOrLabelsArentIDs(t *testing.T) {
	for name, value := range map[string]types.AttributeValue{
		"a text":        rows.Text("t1"),
		"a number":      &types.AttributeValueMemberL{Value: []types.AttributeValue{rows.Number(1)}},
		"an empty text": &types.AttributeValueMemberL{Value: []types.AttributeValue{rows.Text("")}},
	} {
		server := answersWith(t, http.StatusOK, `{}`)
		c, _ := committer(server)
		err := c.Do(t.Context(), func(_ context.Context, tx *Tx) error { tx.Log(rows.Item{"threads": value}); return nil })
		if err == nil || len(server.Requests()) != 0 {
			t.Errorf("%s: the change was saved", name)
		}
		err = c.Do(t.Context(), func(_ context.Context, tx *Tx) error { tx.Log(rows.Item{"labels": value}); return nil })
		if err == nil || len(server.Requests()) != 0 {
			t.Errorf("%s, as labels: the change was saved", name)
		}
	}
}

func TestWithoutListenersNothingIsSaved(t *testing.T) {
	server := answersWith(t, http.StatusOK, `{}`)
	c, _ := committer(server)
	c.listeners = nil
	err := c.Do(t.Context(), func(_ context.Context, tx *Tx) error { tx.Log(nil); return nil })
	if err == nil || len(server.Requests()) != 0 {
		t.Errorf("the error is %v, after %d requests", err, len(server.Requests()))
	}
}

// Whoever asked may have gone, and others are still to hear of it.
func TestTellsEvenIfTheCallerHasGone(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c, _ := committer(answersWith(t, http.StatusOK, `{}`))
	heard := false
	c.listeners = listening(func(ctx context.Context, _ string, _ []string) error {
		cancel()
		heard = ctx.Err() == nil
		return nil
	})
	must(t, c.Do(ctx, func(_ context.Context, tx *Tx) error { tx.Log(naming("t1")); return nil }))
	if !heard {
		t.Error("the listeners stopped with the caller")
	}
}

func TestWaitsASecondAtMostForTheListeners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New(nil, tableName, "a1", listening(func(ctx context.Context, _ string, _ []string) error {
			<-ctx.Done()
			return ctx.Err()
		}))
		start := time.Now()
		c.tell(t.Context(), []string{"t1"})
		if took := time.Since(start); took != time.Second {
			t.Errorf("it waited %s", took)
		}
	})
}

func TestAChangeDoesntFailBecauseOfTheListeners(t *testing.T) {
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	c, _ := committer(answersWith(t, http.StatusOK, `{}`))
	c.account = "secretaccount"
	c.listeners = listening(func(context.Context, string, []string) error { return errors.New("made up") })
	do(t, c, func(tx *Tx) { tx.Log(naming("secretthread")) })
	if said := log.String(); !strings.Contains(said, "level=WARN") || !strings.Contains(said, "made up") || strings.Contains(said, "secret") {
		t.Errorf("the log says %q", said)
	}
}
