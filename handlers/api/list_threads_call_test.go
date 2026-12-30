package api

import (
	"reflect"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
)

func TestListThreads(t *testing.T) {
	for _, list := range []calls.ListThreadsList{"inbox", "all", "unread"} {
		caller := &member{t: t, accounts: []string{"a1", "a2"}}
		reply, err := newHandler(t).ListThreads(t.Context(), calls.ListThreadsRequest{Acct: "a2", List: list}, caller)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := reply.(calls.ListThreads200); !ok || !reflect.DeepEqual(got.Body, onePage) {
			t.Errorf("the reply is %+v", reply)
		}
		if got := partition(caller.servers["a2"].Requests()[0]); got != "A#a2#L#"+string(list) {
			t.Errorf("for %s, it reads %s", list, got)
		}
	}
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
