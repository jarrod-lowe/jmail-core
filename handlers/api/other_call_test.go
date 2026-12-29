package api

import (
	"net/http"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
)

// send gives a request to the dispatcher that rdk generates, as API Gateway would. The account is made up.
func send(t *testing.T, method, path string, signed bool) events.APIGatewayV2HTTPResponse {
	t.Helper()
	t.Setenv("MAIN_TABLE_NAME", "jmail-core-test-main")
	handler, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	dispatcher, err := calls.New(handler)
	if err != nil {
		t.Fatal(err)
	}
	request := events.APIGatewayV2HTTPRequest{RouteKey: "ANY /v1/{path+}", RawPath: path}
	request.RequestContext.AccountID = "111122223333"
	request.RequestContext.HTTP.Method = method
	request.RequestContext.HTTP.Path = path
	if signed {
		request.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
			IAM: &events.APIGatewayV2HTTPRequestContextAuthorizerIAMDescription{
				UserARN: "arn:aws:sts::111122223333:assumed-role/caller/session",
			},
		}
	}
	response, err := dispatcher.Handle(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func check(t *testing.T, response events.APIGatewayV2HTTPResponse, status int, body string) {
	t.Helper()
	if response.StatusCode != status {
		t.Errorf("the status is %d, not %d", response.StatusCode, status)
	}
	if got := response.Headers["content-type"]; got != "application/json" {
		t.Errorf("the content type is %q", got)
	}
	if response.Body != body {
		t.Errorf("the body is %s, not %s", response.Body, body)
	}
}

func TestOtherIsNotImplemented(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/startup"},
		{http.MethodGet, "/v1/accounts/a1/threads/t1"},
		{http.MethodPost, "/v1/accounts/a1/threads:modify"},
		{http.MethodPut, "/v1/accounts/a1/devices/d1"},
		{http.MethodPatch, "/v1/app-settings"},
		{http.MethodDelete, "/v1/app-settings"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			check(t, send(t, tc.method, tc.path, true), http.StatusNotImplemented, `{"error":{"kind":"serverFail"}}`)
		})
	}
}

func TestOtherRefusesARequestWithNoCaller(t *testing.T) {
	check(t, send(t, http.MethodGet, "/v1/startup", false), http.StatusForbidden, `{"error":{"kind":"forbidden"}}`)
}
