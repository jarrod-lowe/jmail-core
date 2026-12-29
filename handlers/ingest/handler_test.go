package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/ingest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

// send makes a request go through the checks against the API's document, as a real one does.
func send(t *testing.T, answer dynamotest.Answer, body string) (int, string) {
	t.Helper()
	h := &Handler{table: "main", client: dynamodb.NewFromConfig(dynamotest.New(t, answer).Config())}
	dispatcher, err := calls.New(h)
	if err != nil {
		t.Fatal(err)
	}
	request := events.APIGatewayV2HTTPRequest{
		RouteKey:       "POST /sys/v1/types/{type}/addresses:resolve",
		PathParameters: map[string]string{"type": "madeup"},
		Headers:        map[string]string{"content-type": "application/json"},
		Body:           body,
	}
	request.RequestContext.AccountID = "000000000000"
	request.RequestContext.HTTP.Method = http.MethodPost
	request.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
		IAM: &events.APIGatewayV2HTTPRequestContextAuthorizerIAMDescription{
			AccountID: "000000000000", UserARN: "arn:aws:sts::000000000000:assumed-role/tester/session",
		},
	}
	reply, err := dispatcher.Handle(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	return reply.StatusCode, reply.Body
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
		"the table can't be read": {
			broken, `{"addresses":[{"kind":"madeup","value":"a"}]}`,
			http.StatusInternalServerError, `{"error":{"kind":"serverFail"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if status, body := send(t, tc.answer, tc.body); status != tc.status || body != tc.want {
				t.Errorf("the reply is %d %s", status, body)
			}
		})
	}
}

func TestOtherTypeCallIsNotImplemented(t *testing.T) {
	if _, err := (&Handler{}).OtherTypeCall(t.Context(), events.APIGatewayV2HTTPRequest{}); !errors.Is(err, httpapi.ErrNotImplemented) {
		t.Errorf("the error is %v", err)
	}
}

func TestNewNeedsTheTableName(t *testing.T) {
	t.Setenv("MAIN_TABLE_NAME", "")
	if _, err := New(t.Context()); err == nil {
		t.Error("New returned no error")
	}
	t.Setenv("MAIN_TABLE_NAME", "main")
	if _, err := New(t.Context()); err != nil {
		t.Error(err)
	}
}
