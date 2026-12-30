package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

// These replies are what the methods return, and not yet what a caller gets. A test can't send a request through rdk's
// dispatcher, as ingest's tests do: the dispatcher first reads who the caller is, with credentials that rdk gives only
// to a deployed function. The tests after a deployment check the whole replies.
func TestEveryCallsReply(t *testing.T) {
	handler := newHandler(t)
	startup, err := handler.Startup(t.Context(), calls.StartupRequest{}, &member{t: t, accounts: []string{"a1"}})
	if err != nil {
		t.Fatal(err)
	}
	request := calls.CheckLimitsRequest{Caller: httpapi.Caller{Role: "tester"}}
	limits, err := handler.CheckLimits(t.Context(), request, &member{t: t, accounts: []string{"a1"}})
	if err != nil {
		t.Fatal(err)
	}
	list, err := handler.ListThreads(
		t.Context(), calls.ListThreadsRequest{Acct: "a1", List: calls.ListThreadsListInbox}, &member{t: t, accounts: []string{"a1"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	apitest.EveryCall(t, "api", map[string]apitest.Reply{
		"startup":     apitest.Returned(t, startup),
		"listThreads": apitest.Returned(t, list),
		"checkLimits": apitest.Returned(t, limits),
		"other":       errorReply(t, handler, http.StatusNotImplemented),
	})
}

// rdk asks the handler for the body of each error that no method answered.
func TestEveryCallsErrors(t *testing.T) {
	handler := newHandler(t)
	for _, operation := range []string{"startup", "listThreads", "checkLimits"} {
		for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusInternalServerError} {
			apitest.Check(t, operation, errorReply(t, handler, status))
		}
	}
}

func errorReply(t *testing.T, handler *Handler, status int) apitest.Reply {
	t.Helper()
	reply := handler.Problem(t.Context(), httpapi.Problem{Status: status})
	body, err := json.Marshal(reply.Body)
	if err != nil {
		t.Fatal(err)
	}
	return apitest.Reply{Status: status, ContentType: reply.ContentType, Body: string(body)}
}
