package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
)

func TestListThreads(t *testing.T) {
	for _, list := range []string{"inbox", "now", "day", "trash", "spam", "all", "unread"} {
		caller := &member{t: t, accounts: []string{"a1", "a2"}}
		reply, err := newHandler(t).ListThreads(t.Context(), calls.ListThreadsRequest{Acct: "a2", List: list}, caller)
		if err != nil {
			t.Fatal(err)
		}
		want := onePage
		if labels.IsPlace(list) && list != labels.Inbox { // the thread is in the inbox now, whatever the list had
			want = calls.ThreadPage{Threads: []calls.ListedThread{}}
		}
		if got, ok := reply.(calls.ListThreads200); !ok || !reflect.DeepEqual(got.Body, want) {
			t.Errorf("the reply is %+v", reply)
		}
		if got := partition(caller.servers["a2"].Requests()[0]); got != "A#a2#L#"+list {
			t.Errorf("for %s, it reads %s", list, got)
		}
	}
}

func TestListThreadsOfAnUnknownList(t *testing.T) {
	caller := &member{t: t, accounts: []string{"a1"}}
	for _, query := range []string{"list=nowhere", "list=Inbox", "list=in%23box", "list=", ""} {
		reply := sendWith(t, caller, getThreads, query, claims())
		apitest.Check(t, "listThreads", reply)
		if want := `{"error":{"fields":[{"in":"query","name":"list"}],"kind":"invalidRequest"}}`; reply.Status != http.StatusBadRequest || !sameJSON(t, reply.Body, want) {
			t.Errorf("for %q the status is %d, and the body %s", query, reply.Status, reply.Body)
		}
	}
	if len(caller.servers) != 0 {
		t.Error("it reads the account's rows")
	}
}

func sameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	var one, other any
	if json.Unmarshal([]byte(a), &one) != nil || json.Unmarshal([]byte(b), &other) != nil {
		return false
	}
	return reflect.DeepEqual(one, other)
}

// Whether there is such an account isn't the caller's to know.
func TestListThreadsOfAnotherAccount(t *testing.T) {
	for name, accounts := range map[string][]string{"a member of another": {"a1"}, "a member of none": nil} {
		caller := &member{t: t, accounts: accounts}
		reply, err := newHandler(t).ListThreads(t.Context(), calls.ListThreadsRequest{Acct: "a2", List: "inbox"}, caller)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := reply.(calls.ListThreads404); !ok || got.Body.Error.Kind != "notFound" {
			t.Errorf("%s: the reply is %#v", name, reply)
		}
		apitest.Check(t, "listThreads", apitest.Returned(t, reply))
	}
}

func TestListThreadsFailsIfTheRowsCannotBeRead(t *testing.T) {
	caller := &member{t: t, accounts: []string{"a1"}, broken: true}
	if reply, err := newHandler(t).ListThreads(t.Context(), calls.ListThreadsRequest{Acct: "a1", List: "inbox"}, caller); err == nil {
		t.Errorf("the reply is %#v, and no error", reply)
	}
}
