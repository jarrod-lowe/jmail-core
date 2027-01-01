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
		"and has none":    {"k", strings.Replace(moveTo(madeUpThread, "day"), `}`, `,"clearTimer":true}`, 1), `{"in":"body","name":"/threads/0/place"}`},
		"both of a timer": {"k", timing(`"timer":{"at":"2027-01-08T18:00:00Z"},"clearTimer":true`), `{"in":"body","name":"/threads/0/clearTimer"}`},
		"clears nothing":  {"k", timing(`"clearTimer":false`), `{"in":"body","name":"/threads/0"}`},
		"no such day":     {"k", timing(`"timer":{"at":"2027-02-29T18:00:00Z"}`), `/threads/0/timer/at`},
		"only a day":      {"k", timing(`"timer":{"at":"2027-01-08"}`), `/threads/0/timer/at`},
		"elsewhere":       {"k", timing(`"timer":{"at":"2027-01-08T18:00:00+13:00"}`), `/threads/0/timer/at`},
		"too far ahead":   {"k", timing(`"timer":{"at":"` + inDays(401) + `"}`), `{"in":"body","name":"/threads/0/timer/at"}`},
		"before 1970":     {"k", timing(`"timer":{"at":"1969-12-31T23:59:59Z"}`), `{"in":"body","name":"/threads/0/timer/at"}`},
		"no time":         {"k", timing(`"timer":{"values":{}}`), `/threads/0/timer`},
		"the old way":     {"k", timing(`"timer":{"day":"2027-01-08"}`), `/threads/0/timer`},
		"where it goes":   {"k", timing(`"timer":{"at":"2027-01-08T18:00:00Z","next":{"id":"now"}}`), `/threads/0/timer`},
		"a list as value": {"k", valued(`"what":["a"]`), `{"in":"body","name":"/threads/0/timer/values/what"}`},
		"no value":        {"k", valued(`"what":null`), `{"in":"body","name":"/threads/0/timer/values/what"}`},
		"two wrong":       {"k", valued(`"a/b":1,"at":1`), `[{"in":"body","name":"/threads/0/timer/values/a~1b"},{"in":"body","name":"/threads/0/timer/values/at"}]`},
		"a name too long": {"k", valued(`"` + strings.Repeat("a", 41) + `":1`), `/threads/0/timer/values/aaaa`},
		"a long text":     {"k", valued(`"what":"` + strings.Repeat("a", 501) + `"`), `{"in":"body","name":"/threads/0/timer/values/what"}`},
		"a large number":  {"k", valued(`"what":1e126`), `{"in":"body","name":"/threads/0/timer/values/what"}`},
		"no such ID":      {"k", valued(`"next":{"id":"nowhere"}`), `{"in":"body","name":"/threads/0/timer/values/next"}`},
		"an ID too long":  {"k", valued(`"next":{"id":"lb_` + strings.Repeat("a", 30) + `"}`), `{"in":"body","name":"/threads/0/timer/values/next"}`},
		"more than an ID": {"k", valued(`"next":{"id":"now","name":"a"}`), `{"in":"body","name":"/threads/0/timer/values/next"}`},
		"a reference":     {"k", valued(`"next":{"ref":"timer.next"}`), `{"in":"body","name":"/threads/0/timer/values/next"}`},
		"too much text":   {"k", valued(sixOf(strings.Repeat("a", 500))), `{"in":"body","name":"/threads/0/timer/values"}`},
		"eleven values":   {"k", valued(`"a":1,"b":1,"c":1,"d":1,"e":1,"f":1,"g":1,"h":1,"i":1,"j":1,"k":1`), `/threads/0/timer/values`},
		"a thread twice":  {"k", `{"threads":[` + ids[0] + `,` + ids[1] + `,` + ids[0] + `]}`, `{"in":"body","name":"/threads/2/id"}`},
		"no threads":      {"k", `{"threads":[]}`, `/threads`},
		"101 threads":     {"k", `{"threads":[` + strings.Join(ids, ",") + `]}`, `/threads`},
		"less than none":  {"k", `{"threads":[{"id":"` + madeUpThread + `","read":true,"arrived":-1}]}`, `/threads/0/arrived`},
		"the older way":   {"k", `{"threads":[{"id":"` + madeUpThread + `","read":true,"seen":"` + storedAt + `"}]}`, `{"in":"body","name":"/threads/0"}`},
		"no such field":   {"k", `{"threads":[{"id":"` + madeUpThread + `","read":false,"flagged":true}]}`, `{"in":"body","name":"/threads/0"}`},
	} {
		if reply := change(t, caller, "a1", tc.key, tc.body); reply.Status != http.StatusBadRequest || !strings.Contains(reply.Body, tc.place) {
			t.Errorf("%s: the reply is %d %s", name, reply.Status, reply.Body)
		}
	}
}

// timing is the body of a request that changes the timer of a thread that isn't there.
func timing(change string) string {
	return fmt.Sprintf(`{"threads":[{"id":%q,%s}]}`, madeUpThread, change)
}

// valued is that with a timer that has these values.
func valued(values string) string {
	return timing(`"timer":{"at":"2027-01-08T18:00:00Z","values":{` + values + `}}`)
}

// sixOf is six values that are this text.
func sixOf(text string) string {
	values := make([]string, 6)
	for n := range values {
		values[n] = fmt.Sprintf(`"v%d":%q`, n, text)
	}
	return strings.Join(values, ",")
}

// inDays is the time that is so many days from now, as JSON has it: with no zeros at the end of the milliseconds.
func inDays(days int) string {
	return time.Now().UTC().AddDate(0, 0, days).Format("2006-01-02T15:04:05.999Z")
}

// A timer is set with a move, changed and cleared, and the reply and the lists say so.
func TestModifyThreadsPutsThemOff(t *testing.T) {
	w := threadstest.New(t, "a1")
	id := w.Store(saying("Hello", ""), nil).ThreadID
	n := 0
	is := func(change, place, timer string) {
		t.Helper()
		n++
		reply := change1(t, w, fmt.Sprint("k", n), id, change)
		var got calls.ModifiedThreads
		if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || reply.Status != http.StatusOK || got.Threads[0].Thread == nil {
			t.Fatalf("%s: the reply is %d %s", change, reply.Status, reply.Body)
		}
		thread := got.Threads[0].Thread
		has := ""
		if thread.Timer != nil {
			has = asJSON(t, thread.Timer)
		}
		if thread.Place != place || has != timer {
			t.Errorf("%s: the thread is in %s, with the timer %s, and not %s", change, thread.Place, has, timer)
		}
		if now := threadOf(t, w, id, "").Thread; !reflect.DeepEqual(now, *thread) {
			t.Errorf("%s: the thread is %+v, not as the reply says", change, now)
		}
		listed := sendWith(t, newReader(t, w), getThreads, "list="+place, claims())
		apitest.Check(t, "listThreads", listed)
		if strings.Contains(listed.Body, `"timer"`) != (timer != "") || !strings.Contains(listed.Body, id) {
			t.Errorf("%s: the list is %s", change, listed.Body)
		}
	}
	far := `"at":"` + inDays(399) + `"`
	values := `"values":{"extraWeek":false,"label":{"id":"` + travel + `"},"next":{"id":"archive"},"times":2.5,"what":"archive"}`
	is(`"place":"day","arrived":1,"timer":{"at":"2020-01-08T18:00:00Z"}`, "day", `{"at":"2020-01-08T18:00:00Z","by":"you","values":{}}`)
	is(`"timer":{`+far+`,`+values+`}`, "day", `{`+far+`,"by":"you",`+values+`}`)
	is(`"place":"archive","arrived":1`, "archive", "")
	is(`"place":"day","arrived":1,"timer":{`+far+`}`, "day", `{`+far+`,"by":"you","values":{}}`)
	is(`"clearTimer":true`, "day", "")
	is(`"timer":{"at":"2027-01-08T18:00:00.123456789Z","values":{}},"clearTimer":false`, "day", `{"at":"2027-01-08T18:00:00.123Z","by":"you","values":{}}`)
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

func TestModifyThreadsPutsLabelsOn(t *testing.T) {
	w := threadstest.New(t, "a1")
	id := w.Store(saying("Hello", ""), nil).ThreadID
	travel, shops := newLabel(t, w, "l1", "Travel"), newLabel(t, w, "l2", "Shops")
	put := func(key, change string) calls.ModifiedThread {
		t.Helper()
		reply := change1(t, w, key, id, change)
		var got calls.ModifiedThreads
		if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || reply.Status != http.StatusOK || len(got.Threads) != 1 {
			t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
		}
		return got.Threads[0]
	}
	both := fmt.Sprintf(`"putOn":[%q,"flagged"]`, travel)
	got := put("k1", both)
	if got.Problem != nil || len(got.Thread.Labels) != 3 || got.Thread.Labels[0].Id != "flagged" || got.Thread.Labels[0].By != "you" ||
		got.Thread.Labels[2].Id != travel || got.Thread.Labels[2].From != nil {
		t.Fatalf("the result is %+v", got)
	}
	counts := func(what, id string, total int64) {
		t.Helper()
		for _, l := range labelsOf(t, w) {
			if string(l.Id) == id && (l.Total != total || l.Unread != total) {
				t.Errorf("%s: the label has %d threads, %d of them unread", what, l.Total, l.Unread)
			}
		}
	}
	list := func(what, list string, want int) {
		t.Helper()
		reply := sendWith(t, newReader(t, w), getThreads, "list="+list, claims())
		apitest.Check(t, "listThreads", reply)
		if reply.Status != http.StatusOK || strings.Count(reply.Body, `"rev"`) != want {
			t.Errorf("%s: the list %s is %d %s", what, list, reply.Status, reply.Body)
		}
	}
	counts("on", travel, 1)
	counts("on", shops, 0)
	list("on", travel, 1)
	list("on", "flagged", 1)
	list("on", shops, 0)
	put("k2", `"place":"trash","arrived":1`)
	counts("in the trash", travel, 0)
	list("in the trash", travel, 0)
	put("k3", `"place":"inbox","arrived":1`)
	counts("out of the trash", travel, 1)

	labelCall(t, w, removeLabel, travel, "", "")
	if reply := change1(t, w, "k1", id, both); reply.Status != http.StatusOK {
		t.Errorf("a repeat from before the label was deleted: the reply is %d %s", reply.Status, reply.Body)
	}
	wrong := func(names ...string) string {
		for i, name := range names {
			names[i] = `{"in":"body","name":"/threads/0/` + name + `"}`
		}
		return `{"error":{"fields":[` + strings.Join(names, ",") + `],"kind":"invalidRequest"}}`
	}
	none := "lb_" + strings.Repeat("a", 26)
	for what, tc := range map[string]struct{ change, body string }{
		"a deleted one":              {fmt.Sprintf(`"putOn":[%q]`, travel), wrong("putOn/0")},
		"one that isn't there":       {fmt.Sprintf(`"putOn":["flagged",%q],"takeOff":[%q]`, none, none[:28]), wrong("putOn/1", "takeOff/0")},
		"a place":                    {`"putOn":["desk"],"takeOff":["inbox"]`, wrong("putOn/0", "takeOff/0")},
		"what core works out":        {`"putOn":["unread"],"takeOff":["all"]`, wrong("putOn/0", "takeOff/0")},
		"no such label":              {`"putOn":["nowhere"]`, wrong("putOn/0")},
		"one twice":                  {`"takeOff":["flagged","flagged"]`, wrong("takeOff/1")},
		"one on and off":             {`"putOn":["flagged"],"takeOff":["flagged"]`, wrong("takeOff/0")},
		"a move with no number, too": {`"putOn":["flagged"],"place":"now"`, wrong("arrived")},
	} {
		if reply := change1(t, w, "wrong", id, tc.change); reply.Status != http.StatusBadRequest || reply.Body != tc.body {
			t.Errorf("%s: the reply is %d %s", what, reply.Status, reply.Body)
		}
	}
	if reply := change1(t, w, "wrong", id, `"putOn":[]`); reply.Status != http.StatusBadRequest || !strings.Contains(reply.Body, `"/threads/0/putOn"`) {
		t.Errorf("no labels: the reply is %d %s", reply.Status, reply.Body)
	}
	if got := put("k4", fmt.Sprintf(`"takeOff":[%q,"flagged"]`, travel)); len(got.Thread.Labels) != 1 {
		t.Errorf("the labels are still %+v", got.Thread.Labels)
	}
}

// change1 changes one thread, as the member of the world's account.
func change1(t *testing.T, w *threadstest.World, key, id, what string) apitest.Reply {
	t.Helper()
	return change(t, newReader(t, w), "a1", key, fmt.Sprintf(`{"threads":[{"id":%q,%s}]}`, id, what))
}

func labelsOf(t *testing.T, w *threadstest.World) []calls.Label {
	t.Helper()
	var got calls.LabelList
	if err := json.Unmarshal([]byte(labelCall(t, w, getLabels, "", "", "").Body), &got); err != nil {
		t.Fatal(err)
	}
	return got.Labels
}

func TestModifyThreadsWithTooManyLabels(t *testing.T) {
	w := threadstest.New(t, "a1")
	id := w.Store(saying("Hello", ""), nil).ThreadID
	ids := make([]string, 10)
	for i := range ids {
		ids[i] = `"` + newLabel(t, w, fmt.Sprint("l", i), fmt.Sprint("Label ", i)) + `"`
	}
	reply := change1(t, w, "k1", id, `"read":true,"arrived":1,"putOn":[`+strings.Join(ids, ",")+`]`)
	var got calls.ModifiedThreads
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || reply.Status != http.StatusOK {
		t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
	}
	if r := got.Threads[0]; r.Problem == nil || *r.Problem != calls.ModifiedThreadProblemTooManyLabels || !r.Thread.Unread || len(r.Thread.Labels) != 1 {
		t.Errorf("the result is %+v", r)
	}
}
