package ingest

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/ingest/limits"
)

const resolve = "POST /sys/v1/types/{type}/addresses:resolve"

// send makes a request go through the checks against the API's document, as a real one does.
func send(t *testing.T, route string, answer dynamotest.Answer, body string) apitest.Reply {
	t.Helper()
	return sendWith(t, route, dynamotest.New(t, answer).Config(), "a1", body)
}

// sendWith does that with this config for AWS, and for this account. Each call gets only what the limits allow it.
func sendWith(t *testing.T, route string, config aws.Config, account, body string) apitest.Reply {
	t.Helper()
	return sendAs(t, &limited{t: t, aws: config, account: account}, route, account, body)
}

func sendAs(t *testing.T, caller limits.Limits, route, account, body string) apitest.Reply {
	t.Helper()
	method, _, _ := strings.Cut(route, " ")
	request := events.APIGatewayV2HTTPRequest{
		RouteKey:       route,
		PathParameters: map[string]string{"type": "madeup", "acct": account},
		Headers:        map[string]string{"content-type": "application/json"},
		Body:           body,
	}
	request.RequestContext.AccountID = "000000000000"
	request.RequestContext.HTTP.Method = method
	request.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
		IAM: &events.APIGatewayV2HTTPRequestContextAuthorizerIAMDescription{
			AccountID: "000000000000", UserARN: "arn:aws:sts::000000000000:assumed-role/tester/session",
		},
	}
	reply, err := dispatcher(t, caller).Handle(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	return apitest.Reply{Status: reply.StatusCode, ContentType: reply.Headers["content-type"], Body: reply.Body}
}

func TestResolveAddresses(t *testing.T) {
	owned := func(r dynamotest.Request) (int, string) {
		key, _ := json.Marshal(r.Body["Key"])
		if string(key) == `{"PK":{"S":"ADDR#madeup#b"},"SK":{"S":"META"}}` {
			return http.StatusOK, `{"Item":{"account":{"S":"a1"}}}`
		}
		return http.StatusOK, `{}`
	}
	broken := func(dynamotest.Request) (int, string) { return dynamotest.Denied() }
	for name, tc := range map[string]struct {
		answer dynamotest.Answer
		body   string
		status int
		want   string
	}{
		"the second is owned": {
			owned, `{"addresses":[{"kind":"madeup","value":"a"},{"kind":"madeup","value":"b"}]}`,
			http.StatusOK, `{"account":"a1"}`,
		},
		"nobody owns it": {owned, `{"addresses":[{"kind":"madeup","value":"a"}]}`, http.StatusOK, `{}`},
		"no addresses": {
			owned, `{"addresses":[]}`,
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":"/addresses"}]}}`,
		},
		"a field that there isn't": {
			owned, `{"addresses":[{"kind":"madeup","value":"b"}],"extra":1}`,
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":""}]}}`,
		},
		"a field that an address hasn't": {
			owned, `{"addresses":[{"kind":"madeup","value":"b","name":"B"}]}`,
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":"/addresses/0"}]}}`,
		},
		"the table can't be read": {
			broken, `{"addresses":[{"kind":"madeup","value":"a"}]}`,
			http.StatusInternalServerError, `{"error":{"kind":"serverFail"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			reply := send(t, resolve, tc.answer, tc.body)
			if reply.Status != tc.status || reply.Body != tc.want {
				t.Errorf("the reply is %d %s", reply.Status, reply.Body)
			}
			apitest.Check(t, "resolveAddresses", reply)
		})
	}
}

func TestEveryCallsReply(t *testing.T) {
	owned := func(dynamotest.Request) (int, string) { return http.StatusOK, `{"Item":{"account":{"S":"a1"}}}` }
	apitest.EveryCall(t, "ingest", map[string]apitest.Reply{
		"resolveAddresses":   send(t, resolve, owned, `{"addresses":[{"kind":"madeup","value":"a"}]}`),
		"prepareMessage":     send(t, prepare, found("A#a1#STATE"), preparation(fileJSON("raw", "text/plain"))),
		"commitMessage":      committed(t),
		"checkAccountLimits": checked(t, madeup.Account, nil),
		"otherTypeCall":      send(t, otherType, owned, `{}`),
	})
}

func TestOtherTypeCallIsNotImplemented(t *testing.T) {
	if _, err := (&Handler{}).OtherTypeCall(t.Context(), events.APIGatewayV2HTTPRequest{}, nil); !errors.Is(err, httpapi.ErrNotImplemented) {
		t.Errorf("the error is %v", err)
	}
}

func TestNewNeedsTheNames(t *testing.T) {
	names := []string{"MAIN_TABLE_NAME", "FILES_BUCKET_NAME"}
	for _, missing := range names {
		for _, name := range names {
			t.Setenv(name, "made-up")
		}
		t.Setenv(missing, "")
		if _, err := New(t.Context()); err == nil {
			t.Errorf("New returned no error without %s", missing)
		}
		t.Setenv(missing, "made-up")
	}
	if _, err := New(t.Context()); err != nil {
		t.Error(err)
	}
}
