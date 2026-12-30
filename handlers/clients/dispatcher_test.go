package clients

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/clients"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

const host = "api.madeup.example"

// configured sets the variables that rdk gives the function, all made up.
func configured(t *testing.T) {
	t.Helper()
	for name, value := range map[string]string{
		"LIVE_URL":                   "wss://live.madeup.example/event/realtime",
		"LIVE_HOST":                  "events.madeup.example",
		"PEOPLE_ISSUER":              "https://issuer.madeup.example/pool",
		"PEOPLE_LOGIN_URL":           "https://login.madeup.example",
		"PEOPLE_WEB_CLIENT_ID":       "madeupweb",
		"PEOPLE_WEB_SCOPES":          "openid madeup/api",
		"PEOPLE_CLI_CLIENT_ID":       "madeupcli",
		"PEOPLE_CLI_SCOPES":          "openid madeup/api madeup/unused",
		"PEOPLE_TWO_WORDS_SCOPES":    "openid",
		"PEOPLE_TWO_WORDS_CLIENT_ID": "madeuptwo",
	} {
		t.Setenv(name, value)
	}
}

func newHandler(t *testing.T) *Handler {
	t.Helper()
	configured(t)
	h, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// ask sends a request through the code that rdk generates for the function.
func ask(t *testing.T, name string, headers map[string]string) apitest.Reply {
	t.Helper()
	d, err := api.New(newHandler(t))
	if err != nil {
		t.Fatal(err)
	}
	request := events.APIGatewayV2HTTPRequest{
		RouteKey: "GET /v1/clients/{name}", RawPath: "/v1/clients/" + name,
		PathParameters: map[string]string{"name": name}, Headers: headers,
	}
	request.RequestContext.HTTP.Method = http.MethodGet
	reply, err := d.Handle(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	contentType := ""
	for name, value := range reply.Headers {
		if http.CanonicalHeaderKey(name) == "Content-Type" {
			contentType = value
		}
	}
	return apitest.Reply{Status: reply.StatusCode, ContentType: contentType, Body: reply.Body}
}

func TestEveryCallsReply(t *testing.T) {
	apitest.EveryCall(t, "clients", map[string]apitest.Reply{"getClient": ask(t, "web", map[string]string{"host": host})})
}

// rdk asks the handler for the body of each error that no method answered.
func TestEveryCallsErrors(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError} {
		reply := newHandler(t).Problem(t.Context(), httpapi.Problem{Status: status})
		body, err := json.Marshal(reply.Body)
		if err != nil {
			t.Fatal(err)
		}
		apitest.Check(t, "getClient", apitest.Reply{Status: status, ContentType: reply.ContentType, Body: string(body)})
	}
}
