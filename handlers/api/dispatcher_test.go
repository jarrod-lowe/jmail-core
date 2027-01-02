package api

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

const (
	getStartup     = "GET /v1/startup"
	getWords       = "GET /v1/words"
	getThreads     = "GET /v1/accounts/{acct}/threads"
	getThread      = "GET /v1/accounts/{acct}/threads/{thread}"
	getContent     = "GET /v1/accounts/{acct}/messages/{message}/content/{version}"
	postLinks      = "POST /v1/accounts/{acct}/files:link"
	postChanges    = "POST /v1/accounts/{acct}/threads:modify"
	postMarks      = "POST /v1/accounts/{acct}/messages:modify"
	postMessage    = "POST /v1/accounts/{acct}/messages"
	patchMessage   = "PATCH /v1/accounts/{acct}/messages/{message}"
	postSearch     = "POST /v1/accounts/{acct}/search"
	getLabels      = "GET /v1/accounts/{acct}/labels"
	postLabel      = "POST /v1/accounts/{acct}/labels"
	patchLabel     = "PATCH /v1/accounts/{acct}/labels/{label}"
	removeLabel    = "DELETE /v1/accounts/{acct}/labels/{label}"
	postRestore    = "POST /v1/accounts/{acct}/labels:restore"
	getRules       = "GET /v1/accounts/{acct}/rules"
	getDefaults    = "GET /v1/default-rules"
	getRuleParts   = "GET /v1/rule-parts"
	postRule       = "POST /v1/accounts/{acct}/rules"
	patchRule      = "PATCH /v1/accounts/{acct}/rules/{rule}"
	removeRule     = "DELETE /v1/accounts/{acct}/rules/{rule}"
	getContacts    = "GET /v1/accounts/{acct}/contacts"
	postContact    = "POST /v1/accounts/{acct}/contacts"
	patchContact   = "PATCH /v1/accounts/{acct}/contacts/{contact}"
	removeContact  = "DELETE /v1/accounts/{acct}/contacts/{contact}"
	postFind       = "POST /v1/accounts/{acct}/contacts:find"
	getCheckLimits = "GET /sys/v1/checks/limits"
)

const (
	issuer  = "https://issuer.example/pool"
	subject = "made-up-subject"
)

// claims are those of a token that API Gateway lets through.
func claims() map[string]string {
	return map[string]string{
		"iss": issuer, "sub": subject, "client_id": "made-up-app", "token_use": "access", "scope": "jmail-core/api",
	}
}

// send makes a request, with a path and a query that are good for its route.
func send(t *testing.T, caller limits.Limits, route string, token map[string]string) apitest.Reply {
	t.Helper()
	return sendWith(t, caller, route, map[string]string{getThreads: "list=inbox", getWords: "lang=mi", getRuleParts: "lang=mi"}[route], token)
}

func sendWith(t *testing.T, caller limits.Limits, route, query string, token map[string]string) apitest.Reply {
	t.Helper()
	return sendTo(t, caller, route, map[string]map[string]string{
		getThreads: {"acct": "a1"}, getThread: {"acct": "a1", "thread": madeUpThread},
		getContent: {"acct": "a1", "message": madeUpThread, "version": strings.Repeat("0", 64)},
		postLinks:  {"acct": "a1"}, postChanges: {"acct": "a1"}, postMarks: {"acct": "a1"}, postSearch: {"acct": "a1"}, postMessage: {"acct": "a1"},
		patchMessage: {"acct": "a1", "message": madeUpThread},
		getLabels:    {"acct": "a1"}, postLabel: {"acct": "a1"}, postRestore: {"acct": "a1"}, getRules: {"acct": "a1"},
		patchLabel: {"acct": "a1", "label": travel}, removeLabel: {"acct": "a1", "label": travel},
		postRule: {"acct": "a1"}, patchRule: {"acct": "a1", "rule": "join"}, removeRule: {"acct": "a1", "rule": "join"},
		getContacts: {"acct": "a1"}, postContact: {"acct": "a1"}, postFind: {"acct": "a1"},
		patchContact: {"acct": "a1", "contact": noContact}, removeContact: {"acct": "a1", "contact": noContact},
	}[route], query, token)
}

func sendTo(
	t *testing.T, caller limits.Limits, route string, path map[string]string, query string, token map[string]string,
) apitest.Reply {
	t.Helper()
	return sendBody(t, caller, route, path, query, "", token)
}

// sendBody makes a request go through the checks of the token and against the API's document, as a real one does. The
// routes are written out again from rdk-managed/api/api/dispatch.go.
func sendBody(
	t *testing.T, caller limits.Limits, route string, path map[string]string, query, body string, token map[string]string,
) apitest.Reply {
	t.Helper()
	return sendHeaders(t, caller, route, path, query, body, token, nil)
}

func sendHeaders(
	t *testing.T, caller limits.Limits, route string, path map[string]string, query, body string, token, headers map[string]string,
) apitest.Reply {
	t.Helper()
	h := newHandler(t)
	d := apitest.Dispatcher(t, "api", h, map[string]httpapi.Route{
		getStartup: apitest.Route(t, "api", "startup", h.Startup),
		getWords:   apitest.Route(t, "api", "words", h.Words, httpapi.Parameter{Name: "lang", In: "query", Field: "Lang"}),
		getThreads: apitest.Route(t, "api", "listThreads", h.ListThreads,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "list", In: "query", Field: "List"}, httpapi.Parameter{Name: "before", In: "query", Field: "Before"}),
		getThread: apitest.Route(t, "api", "getThread", h.GetThread, httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"},
			httpapi.Parameter{Name: "thread", In: "path", Field: "Thread"}, httpapi.Parameter{Name: "content", In: "query", Field: "Content"},
			httpapi.Parameter{Name: "before", In: "query", Field: "Before"}),
		getContent: apitest.Route(t, "api", "getContent", h.GetContent, httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"},
			httpapi.Parameter{Name: "message", In: "path", Field: "Message"}, httpapi.Parameter{Name: "version", In: "path", Field: "Version"}),
		postLinks: apitest.Route(t, "api", "linkFiles", h.LinkFiles, httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}),
		postChanges: apitest.Route(t, "api", "modifyThreads", h.ModifyThreads,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "Idempotency-Key", In: "header", Field: "IdempotencyKey"}),
		postMarks: apitest.Route(t, "api", "modifyMessages", h.ModifyMessages,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "Idempotency-Key", In: "header", Field: "IdempotencyKey"}),
		postMessage: apitest.Route(t, "api", "createMessage", h.CreateMessage,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "Idempotency-Key", In: "header", Field: "IdempotencyKey"}),
		patchMessage: apitest.Route(t, "api", "changeMessage", h.ChangeMessage, httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"},
			httpapi.Parameter{Name: "message", In: "path", Field: "Message"}, httpapi.Parameter{Name: "Idempotency-Key", In: "header", Field: "IdempotencyKey"}),
		postSearch: apitest.Route(t, "api", "search", h.Search, httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}),
		getLabels:  apitest.Route(t, "api", "listLabels", h.ListLabels, httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}),
		postLabel: apitest.Route(t, "api", "createLabel", h.CreateLabel,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "Idempotency-Key", In: "header", Field: "IdempotencyKey"}),
		patchLabel: apitest.Route(t, "api", "renameLabel", h.RenameLabel,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "label", In: "path", Field: "Label"}),
		removeLabel: apitest.Route(t, "api", "deleteLabel", h.DeleteLabel,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "label", In: "path", Field: "Label"}),
		postRestore: apitest.Route(t, "api", "restoreLabel", h.RestoreLabel, httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}),
		getRules:    apitest.Route(t, "api", "listRules", h.ListRules, httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}),
		getDefaults: apitest.Route(t, "api", "listDefaultRules", h.ListDefaultRules),
		getRuleParts: apitest.Route(t, "api", "listRuleParts", h.ListRuleParts,
			httpapi.Parameter{Name: "lang", In: "query", Field: "Lang"}, httpapi.Parameter{Name: "If-None-Match", In: "header", Field: "IfNoneMatch"}),
		postRule: apitest.Route(t, "api", "createRule", h.CreateRule,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "Idempotency-Key", In: "header", Field: "IdempotencyKey"}),
		patchRule: apitest.Route(t, "api", "changeRule", h.ChangeRule,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "rule", In: "path", Field: "Rule"}),
		removeRule: apitest.Route(t, "api", "deleteRule", h.DeleteRule,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "rule", In: "path", Field: "Rule"}),
		getContacts: apitest.Route(t, "api", "listContacts", h.ListContacts, httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}),
		postContact: apitest.Route(t, "api", "createContact", h.CreateContact,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "Idempotency-Key", In: "header", Field: "IdempotencyKey"}),
		patchContact: apitest.Route(t, "api", "changeContact", h.ChangeContact,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "contact", In: "path", Field: "Contact"}),
		removeContact: apitest.Route(t, "api", "deleteContact", h.DeleteContact,
			httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}, httpapi.Parameter{Name: "contact", In: "path", Field: "Contact"}),
		postFind:       apitest.Route(t, "api", "findContact", h.FindContact, httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}),
		getCheckLimits: apitest.Route(t, "api", "checkLimits", h.CheckLimits),
	}, func(context.Context, events.APIGatewayV2HTTPRequest) (any, error) { return caller, nil })
	request := events.APIGatewayV2HTTPRequest{RouteKey: route, RawQueryString: query, PathParameters: path, Body: body, Headers: map[string]string{}}
	maps.Copy(request.Headers, headers)
	if body != "" {
		request.Headers["content-type"] = "application/json"
	}
	asked, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	for name := range asked {
		if request.QueryStringParameters == nil {
			request.QueryStringParameters = map[string]string{}
		}
		request.QueryStringParameters[name] = asked.Get(name)
	}
	request.RequestContext.HTTP.Method, _, _ = strings.Cut(route, " ")
	if token != nil {
		request.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
			JWT: &events.APIGatewayV2HTTPRequestContextAuthorizerJWTDescription{Claims: token},
		}
	}
	reply, err := d.Handle(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	return apitest.Reply{Status: reply.StatusCode, ContentType: reply.Headers["content-type"], CacheControl: reply.Headers["cache-control"], ETag: reply.Headers["etag"], RetryAfter: reply.Headers["retry-after"], Body: reply.Body}
}

// API Gateway refuses these before the function gets them. The function has to refuse them too, in case a route loses
// its check. The tests after a deployment can't try an ID token, as only a person's login gives one.
func TestOnlyAnAccessTokenWithOurScopeGetsIn(t *testing.T) {
	for name, token := range map[string]map[string]string{
		"no token":         nil,
		"an ID token":      with("token_use", "id"),
		"no scope":         with("scope", ""),
		"another scope":    with("scope", "jmail-core/unused openid"),
		"nobody's":         with("sub", ""),
		"no issuer's":      with("iss", ""),
		"of no known kind": with("token_use", ""),
	} {
		for _, route := range []string{getStartup, getWords, getThreads, getThread, getContent, postLinks, postChanges, postMessage, patchMessage, postSearch, getLabels, postLabel, patchLabel, removeLabel, postRestore, getRules, postRule, patchRule, removeRule, getContacts, postContact, patchContact, removeContact, postFind, getCheckLimits} {
			t.Run(fmt.Sprintf("%s, %s", name, route), func(t *testing.T) {
				reply := send(t, &member{t: t, accounts: []string{"a1"}}, route, token)
				if reply.Status != http.StatusForbidden || reply.Body != `{"error":{"kind":"forbidden"}}` {
					t.Errorf("the status is %d, not 403, or the body is not core's", reply.Status)
				}
			})
		}
	}
}

func with(claim, value string) map[string]string {
	changed := claims()
	changed[claim] = value
	return changed
}
