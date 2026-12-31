package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit/committest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// markMessages asks for messages to be marked. There is no key in the request if it is empty.
func markMessages(t *testing.T, caller limits.Limits, account, key, body string) apitest.Reply {
	t.Helper()
	headers := map[string]string{}
	if key != "" {
		headers["idempotency-key"] = key
	}
	reply := sendHeaders(t, caller, postMarks, map[string]string{"acct": account}, "", body, claims(), headers)
	apitest.Check(t, "modifyMessages", reply)
	return reply
}

func marksOf(thread string, read bool, messages ...string) string {
	return fmt.Sprintf(`{"thread":%q,"messages":["%s"],"read":%t}`, thread, strings.Join(messages, `","`), read)
}

// twoMessages stores two messages in one thread, and gives that and them, the older first.
func twoMessages(t *testing.T, w *threadstest.World) (thread string, messages []string) {
	t.Helper()
	for range 2 {
		stored := w.Store(saying("Hello", ""), func(e *contract.Envelope, _ *[]intake.File) {
			e.Threading = contract.Threading{Own: e.DedupeKey, Joins: []string{"conversation"}}
			e.Participants = []contract.Participant{{Role: contract.RoleFrom, Address: contract.Address{Kind: "madeup", Value: "one@madeup.example"}}}
		})
		thread, messages = stored.ThreadID, append(messages, stored.MessageID)
	}
	return thread, messages
}

func TestModifyMessages(t *testing.T) {
	w := threadstest.New(t, "a1")
	id, messages := twoMessages(t, w)
	mark := func(key string, read bool, messages ...string) calls.ListedThread {
		t.Helper()
		reply := markMessages(t, newReader(t, w), "a1", key, marksOf(id, read, messages...))
		if reply.Status != http.StatusOK || reply.CacheControl != "no-store" {
			t.Fatalf("the reply is %d %s, with the cache control %q", reply.Status, reply.Body, reply.CacheControl)
		}
		var got calls.ModifiedMessages
		if err := json.Unmarshal([]byte(reply.Body), &got); err != nil {
			t.Fatal(err)
		}
		return got.Thread
	}
	unread := func(what string, want ...bool) {
		t.Helper()
		now := threadOf(t, w, id, "")
		got := []bool{now.Thread.Unread}
		for _, m := range slices.Backward(now.Messages) {
			got = append(got, !m.Read)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: whether the thread and each message are unread is %v, not %v", what, got, want)
		}
	}
	mark("k1", true, messages...)
	unread("all read", false, false, false)
	if got := mark("k2", false, messages[0]); !got.Unread || got.Id != id || got.Rev != threadOf(t, w, id, "").Thread.Rev {
		t.Errorf("the thread is %+v", got)
	}
	unread("the older one unread", true, true, false)
	mark("k3", true, messages[0])
	if got := mark("k2", false, messages[0]); got.Unread {
		t.Error("a repeat changed the thread")
	}
	unread("after a repeat", false, false, false)
	reply := markMessages(t, newReader(t, w), "a1", "k2", marksOf(id, false, messages...))
	if reply.Status != http.StatusConflict || reply.Body != `{"error":{"fields":[{"in":"header","name":"Idempotency-Key"}],"kind":"conflict"}}` {
		t.Errorf("the key with another request: the reply is %d %s", reply.Status, reply.Body)
	}
}

func TestModifyMessagesTellsTheListeners(t *testing.T) {
	w := threadstest.New(t, "a1")
	id, messages := twoMessages(t, w)
	h, heard := newHandler(t), &committest.Heard{}
	h.listeners = func(aws.Config) commit.Listeners { return heard }
	request := calls.ModifyMessagesRequest{Caller: asSubject().Caller, Acct: "a1", IdempotencyKey: "k1"}
	request.Body = calls.MessagesChange{Thread: id, Messages: messages, Read: true}
	if reply, err := h.ModifyMessages(t.Context(), request, newReader(t, w)); err != nil {
		t.Fatalf("the reply is %#v, with the error %v", reply, err)
	}
	heard.Expect(t, "two messages of a thread", "a1/"+id)
}

func TestModifyMessagesRefusesWhatIsWrong(t *testing.T) {
	w := threadstest.New(t, "a1")
	id, messages := twoMessages(t, w)
	own := w.Store(saying("Hello", ""), func(e *contract.Envelope, _ *[]intake.File) { e.Direction = contract.DirectionOut })
	ids := make([]string, 101)
	for i := range ids {
		ids[i] = threadstest.ID(i)
	}
	good := marksOf(id, true, messages...)
	notFound := `{"error":{"kind":"notFound"}}`
	wrong := func(names ...string) string {
		for i, name := range names {
			names[i] = `{"in":"body","name":"` + name + `"}`
		}
		return `{"error":{"fields":[` + strings.Join(names, ",") + `],"kind":"invalidRequest"}}`
	}
	for name, tc := range map[string]struct {
		key, body string
		status    int
		reply     string // a part of it
	}{
		"no key":                      {"", good, 400, `{"in":"header","name":"Idempotency-Key"}`},
		"a message twice":             {"k", marksOf(id, true, messages[0], messages[1], messages[0], messages[0]), 400, wrong("/messages/2", "/messages/3")},
		"one of the account's own":    {"k", marksOf(own.ThreadID, false, own.MessageID), 400, wrong("/messages/0")},
		"no messages":                 {"k", `{"thread":"` + id + `","messages":[],"read":true}`, 400, `/messages`},
		"101 messages":                {"k", marksOf(id, true, ids...), 400, `/messages`},
		"100 that aren't there":       {"k", marksOf(id, true, ids[:100]...), 404, notFound},
		"not said how":                {"k", `{"thread":"` + id + `","messages":["` + messages[0] + `"]}`, 400, `/read`},
		"no thread":                   {"k", `{"messages":["` + messages[0] + `"],"read":true}`, 400, `/thread`},
		"no such field":               {"k", strings.Replace(good, `"read"`, `"done":true,"read"`, 1), 400, `invalidRequest`},
		"a thread that isn't there":   {"k", marksOf(madeUpThread, true, messages...), 404, notFound},
		"a message that isn't there":  {"k", marksOf(id, true, messages[0], madeUpThread), 404, notFound},
		"a message of another thread": {"k", marksOf(id, true, messages[0], own.MessageID), 404, notFound},
	} {
		if reply := markMessages(t, newReader(t, w), "a1", tc.key, tc.body); reply.Status != tc.status || !strings.Contains(reply.Body, tc.reply) {
			t.Errorf("%s: the reply is %d %s", name, reply.Status, reply.Body)
		}
	}
	if reply := markMessages(t, newReader(t, w), "a2", "k", good); reply.Status != http.StatusNotFound || reply.Body != notFound {
		t.Errorf("another account: the reply is %d %s", reply.Status, reply.Body)
	}
	nobody := &reader{&member{t: t, accounts: []string{"a1"}, noUser: true}, w}
	if reply := markMessages(t, nobody, "a1", "k", good); reply.Status != http.StatusForbidden || reply.Body != `{"error":{"kind":"forbidden"}}` {
		t.Errorf("a login that is nobody's: the reply is %d %s", reply.Status, reply.Body)
	}
	for _, m := range threadOf(t, w, id, "").Messages {
		if m.Read {
			t.Error("a message is read")
		}
	}
}

func TestModifyMessagesThatLosesToOtherChanges(t *testing.T) {
	table, lose := dynamotest.NewTable(t, dynamotest.Faults{}), false
	w := threadstest.NewOn(t, "a1", dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if lose && r.Operation == "TransactWriteItems" {
			return dynamotest.Cancelled("TransactionConflict")
		}
		return table.Answer(r)
	}))
	id, messages := twoMessages(t, w)
	lose = true
	if reply := markMessages(t, newReader(t, w), "a1", "k1", marksOf(id, true, messages...)); reply.Status != http.StatusConflict || reply.Body != `{"error":{"kind":"conflict"}}` {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
}
