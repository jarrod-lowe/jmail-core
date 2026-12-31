package api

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
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit/committest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

const storedAt = "2026-12-30T00:15:00.123Z" // when the first message of a world came

// change asks for changes to threads. There is no key in the request if it is empty.
func change(t *testing.T, caller limits.Limits, account, key, body string) apitest.Reply {
	t.Helper()
	headers := map[string]string{}
	if key != "" {
		headers["idempotency-key"] = key // API Gateway gives names in small letters
	}
	reply := sendHeaders(t, caller, postChanges, map[string]string{"acct": account}, "", body, claims(), headers)
	apitest.Check(t, "modifyThreads", reply)
	return reply
}

func markRead(thread string) string {
	return fmt.Sprintf(`{"threads":[{"id":%q,"read":true,"arrived":1}]}`, thread)
}

func markUnread(thread string) string {
	return fmt.Sprintf(`{"threads":[{"id":%q,"read":false}]}`, thread)
}

func moveTo(thread, place string) string {
	return fmt.Sprintf(`{"threads":[{"id":%q,"place":%q,"arrived":1}]}`, thread, place)
}

func TestModifyThreads(t *testing.T) {
	w := threadstest.New(t, "a1")
	stored := w.Store(saying("Hello", ""), nil)
	before := threadOf(t, w, stored.ThreadID, "")
	body := fmt.Sprintf(`{"threads":[{"id":%q,"read":false},{"id":%q,"read":true,"arrived":1}]}`, madeUpThread, stored.ThreadID)
	reply := change(t, newReader(t, w), "a1", "k1", body)
	if reply.Status != http.StatusOK || reply.CacheControl != "no-store" {
		t.Fatalf("the status is %d, and nothing may keep the reply: %q", reply.Status, reply.CacheControl)
	}
	var got calls.ModifiedThreads
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Threads) != 2 {
		t.Fatalf("there are %d results", len(got.Threads))
	}
	if r := got.Threads[0]; r.Id != madeUpThread || r.Thread != nil || r.Problem == nil || *r.Problem != calls.ModifiedThreadProblemNotFound {
		t.Errorf("a thread that isn't there: %+v", r)
	}
	r := got.Threads[1]
	if r.Id != stored.ThreadID || r.Problem != nil || r.Thread == nil || r.Thread.Unread || r.Thread.Subject != "Made up" {
		t.Fatalf("the thread that is there: %+v", r)
	}
	after := threadOf(t, w, stored.ThreadID, "")
	if !before.Thread.Unread || after.Thread.Unread || !after.Messages[0].Read || after.Thread.Rev != r.Thread.Rev {
		t.Error("the thread isn't as the reply says")
	}
	if again := change(t, newReader(t, w), "a1", "k1", body); again != reply {
		t.Error("a repeat has another reply, though nothing changed in between")
	}
}

// The listeners get the credentials of the account, as no others may send.
func TestModifyThreadsTellsTheListeners(t *testing.T) {
	w := threadstest.New(t, "a1")
	id := w.Store(saying("Hello", ""), nil).ThreadID
	h, heard, address := newHandler(t), &committest.Heard{}, ""
	h.listeners = func(config aws.Config) commit.Listeners {
		address = *config.BaseEndpoint
		return heard
	}
	request := calls.ModifyThreadsRequest{Caller: asSubject().Caller, Acct: "a1", IdempotencyKey: "k1"}
	request.Body.Threads = []calls.ThreadChange{{Id: id, Read: new(true), Arrived: new(int64(1))}, {Id: madeUpThread, Read: new(false)}}
	if reply, err := h.ModifyThreads(t.Context(), request, newReader(t, w)); err != nil {
		t.Fatalf("the reply is %#v, with the error %v", reply, err)
	}
	heard.Expect(t, "one of two threads is there", "a1/"+id)
	if address == "" {
		t.Error("the listeners have no credentials")
	}
}

func TestModifyThreadsRefusesWhatIsWrong(t *testing.T) {
	caller := newReader(t, threadstest.New(t, "a1"))
	ids := make([]string, 101)
	for i := range ids {
		ids[i] = fmt.Sprintf(`{"id":"%s%c%c","read":false}`, strings.Repeat("a", 24), 'a'+i/26, 'a'+i%26)
	}
	most := `{"threads":[` + strings.Join(ids[:100], ",") + `]}`
	if reply := change(t, caller, "a1", "k1", most); reply.Status != http.StatusOK || strings.Count(reply.Body, `"notFound"`) != 100 {
		t.Errorf("100 threads: the status is %d", reply.Status)
	}
	good := markUnread(madeUpThread)
	for name, tc := range map[string]struct{ key, body, place string }{
		"no key":          {"", good, `{"in":"header","name":"Idempotency-Key"}`},
		"a key too long":  {strings.Repeat("k", 256), good, `{"in":"header","name":"Idempotency-Key"}`},
		"a space in it":   {"a b", good, `{"in":"header","name":"Idempotency-Key"}`},
		"no number":       {"k", `{"threads":[{"id":"` + madeUpThread + `","read":true}]}`, `{"in":"body","name":"/threads/0/arrived"}`},
		"no change":       {"k", `{"threads":[{"id":"` + madeUpThread + `"}]}`, `{"in":"body","name":"/threads/0"}`},
		"both, with none": {"k", `{"threads":[{"id":"` + madeUpThread + `","read":false,"place":"now"}]}`, `{"in":"body","name":"/threads/0/arrived"}`},
		"none to move":    {"k", `{"threads":[{"id":"` + madeUpThread + `","place":"now"}]}`, `{"in":"body","name":"/threads/0/arrived"}`},
		"no such place":   {"k", moveTo(madeUpThread, "nowhere"), `{"in":"body","name":"/threads/0/place"}`},
		"a list":          {"k", moveTo(madeUpThread, "unread"), `{"in":"body","name":"/threads/0/place"}`},
		"it needs a day":  {"k", moveTo(madeUpThread, "day"), `{"in":"body","name":"/threads/0/place"}`},
		"a thread twice":  {"k", `{"threads":[` + ids[0] + `,` + ids[1] + `,` + ids[0] + `]}`, `{"in":"body","name":"/threads/2/id"}`},
		"no threads":      {"k", `{"threads":[]}`, `/threads`},
		"101 threads":     {"k", `{"threads":[` + strings.Join(ids, ",") + `]}`, `/threads`},
		"less than none":  {"k", `{"threads":[{"id":"` + madeUpThread + `","read":true,"arrived":-1}]}`, `/threads/0/arrived`},
		"the old way":     {"k", `{"threads":[{"id":"` + madeUpThread + `","read":true,"seen":"` + storedAt + `"}]}`, `{"in":"body","name":"/threads/0"}`},
		"no such field":   {"k", `{"threads":[{"id":"` + madeUpThread + `","read":false,"flagged":true}]}`, `{"in":"body","name":"/threads/0"}`},
	} {
		if reply := change(t, caller, "a1", tc.key, tc.body); reply.Status != http.StatusBadRequest || !strings.Contains(reply.Body, tc.place) {
			t.Errorf("%s: the reply is %d %s", name, reply.Status, reply.Body)
		}
	}
}

func TestModifyThreadsWithAKeyOfAnotherRequest(t *testing.T) {
	w := threadstest.New(t, "a1")
	id := w.Store(saying("Hello", ""), nil).ThreadID
	change(t, newReader(t, w), "a1", "k1", markRead(id))
	reply := change(t, newReader(t, w), "a1", "k1", markUnread(id))
	if reply.Status != http.StatusConflict || reply.Body != `{"error":{"fields":[{"in":"header","name":"Idempotency-Key"}],"kind":"conflict"}}` {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
	if threadOf(t, w, id, "").Thread.Unread {
		t.Error("the thread changed")
	}
}

// It isn't a failure of core's, so it isn't a 500, which would set off an alarm.
func TestModifyThreadsThatLosesToOtherChanges(t *testing.T) {
	table, lose := dynamotest.NewTable(t, dynamotest.Faults{}), false
	w := threadstest.NewOn(t, "a1", dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if lose && r.Operation == "TransactWriteItems" {
			return dynamotest.Cancelled("TransactionConflict")
		}
		return table.Answer(r)
	}))
	id := w.Store(saying("Hello", ""), nil).ThreadID
	lose = true
	if reply := change(t, newReader(t, w), "a1", "k1", markRead(id)); reply.Status != http.StatusConflict || reply.Body != `{"error":{"kind":"conflict"}}` {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
}

func TestModifyThreadsOfAnotherAccount(t *testing.T) {
	w := threadstest.New(t, "a1")
	id := w.Store(saying("Hello", ""), nil).ThreadID
	if reply := change(t, newReader(t, w), "a2", "k1", markRead(id)); reply.Status != http.StatusNotFound || reply.Body != `{"error":{"kind":"notFound"}}` {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
}

func TestModifyThreadsOfALoginThatIsNobodys(t *testing.T) {
	w := threadstest.New(t, "a1")
	id := w.Store(saying("Hello", ""), nil).ThreadID
	caller := &reader{&member{t: t, accounts: []string{"a1"}, noUser: true}, w}
	if reply := change(t, caller, "a1", "k1", markRead(id)); reply.Status != http.StatusForbidden || reply.Body != `{"error":{"kind":"forbidden"}}` {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
	if !threadOf(t, w, id, "").Thread.Unread {
		t.Error("the thread changed")
	}
}

func TestModifyThreadsMovesThem(t *testing.T) {
	w := threadstest.New(t, "a1")
	id := w.Store(saying("Hello", ""), nil).ThreadID
	move := func(key, body string) calls.ModifiedThread {
		t.Helper()
		reply := change(t, newReader(t, w), "a1", key, body)
		var got calls.ModifiedThreads
		if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || reply.Status != http.StatusOK || len(got.Threads) != 1 || got.Threads[0].Thread == nil {
			t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
		}
		return got.Threads[0]
	}
	moved := move("k1", moveTo(id, "archive"))
	if moved.Problem != nil || moved.Thread.Place != "archive" || len(moved.Thread.Labels) != 1 {
		t.Fatalf("the result is %+v", moved)
	}
	if l := moved.Thread.Labels[0]; l.Id != "archive" || l.By != "you" || l.From == nil || *l.From != "inbox" || time.Since(l.At).Abs() > time.Minute {
		t.Errorf("its label is %+v", l)
	}
	if now := threadOf(t, w, id, "").Thread; !reflect.DeepEqual(now, *moved.Thread) {
		t.Errorf("the thread is %+v, not as the reply says", now)
	}
	both := move("k3", fmt.Sprintf(`{"threads":[{"id":%q,"place":"desk","read":true,"arrived":1}]}`, id))
	if both.Problem != nil || both.Thread.Place != "desk" || both.Thread.Unread {
		t.Errorf("moved and marked read, the thread is %+v", both.Thread)
	}
	move("k4", moveTo(id, "archive"))
	old := move("k2", strings.Replace(moveTo(id, "trash"), `"arrived":1`, `"arrived":0`, 1))
	if old.Problem == nil || *old.Problem != calls.ModifiedThreadProblemConflict || old.Thread.Place != "archive" {
		t.Errorf("the result of a move that crosses a message is %+v", old)
	}
}

// Some of the changes are saved, and there is no time for the rest. It isn't a failure, and the same request does the rest.
func TestModifyThreadsThatRunsOutOfTime(t *testing.T) {
	w := threadstest.New(t, "a1")
	id := w.Store(saying("Hello", ""), nil).ThreadID
	h := newHandler(t)
	request := calls.ModifyThreadsRequest{Caller: asSubject().Caller, Acct: "a1", IdempotencyKey: "k1"}
	request.Body.Threads = []calls.ThreadChange{{Id: id, Read: new(true), Arrived: new(int64(1))}}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	reply, err := h.ModifyThreads(ctx, request, newReader(t, w))
	if got, ok := reply.(calls.ModifyThreads409); err != nil || !ok || got.Body.Error.Kind != calls.ErrorErrorKindConflict || got.Body.Error.Fields != nil {
		t.Errorf("the reply is %#v, with the error %v", reply, err)
	}
	if reply, err := h.ModifyThreads(t.Context(), request, newReader(t, w)); err != nil || reply.(calls.ModifyThreads200).Body.Threads[0].Thread.Unread {
		t.Errorf("sent again, the reply is %#v, with the error %v", reply, err)
	}
}
