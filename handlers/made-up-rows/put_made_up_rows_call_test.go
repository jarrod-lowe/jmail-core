package madeuprows

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/made-up-rows"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

type caller struct{ config aws.Config }

func (c caller) MadeUp(context.Context) (aws.Config, error) { return c.config, nil }

func put(t *testing.T, server *dynamotest.Server) (calls.PutMadeUpRowsReply, error) {
	t.Helper()
	t.Setenv("MAIN_TABLE_NAME", "jmail-core-test-main")
	handler, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	request := calls.PutMadeUpRowsRequest{Caller: httpapi.Caller{Role: "tester"}}
	return handler.PutMadeUpRows(t.Context(), request, caller{server.Config()})
}

func TestPutMadeUpRowsWritesThemTogether(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return http.StatusOK, `{}` })
	reply, err := put(t, server)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reply.(calls.PutMadeUpRows204); !ok {
		t.Errorf("the reply is %#v", reply)
	}
	requests := server.Requests()
	if len(requests) != 1 || requests[0].Operation != "TransactWriteItems" {
		t.Fatalf("the requests are %v", requests)
	}
	got, err := json.Marshal(requests[0].Body["TransactItems"])
	if err != nil {
		t.Fatal(err)
	}
	const table = `"TableName":"jmail-core-test-main"`
	want := `[{"Put":{"Item":{"PK":{"S":"LOGIN#iam#tester"},"SK":{"S":"ACCT#madeup1"}},` + table + `}},` +
		`{"Put":{"Item":{"PK":{"S":"A#madeup1#STATE"},"SK":{"S":"META"},"language":{"S":"en"}},` + table + `}},` +
		`{"Put":{"Item":{"PK":{"S":"A#madeup2#STATE"},"SK":{"S":"META"},"language":{"S":"en"}},` + table + `}}]`
	if string(got) != want {
		t.Errorf("it wrote\n%s\nnot\n%s", got, want)
	}
}

func TestPutMadeUpRowsFailsIfAWSRefuses(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() })
	if reply, err := put(t, server); err == nil {
		t.Errorf("the reply is %#v, and no error", reply)
	}
}

func TestNewNeedsTheTableName(t *testing.T) {
	t.Setenv("MAIN_TABLE_NAME", "")
	if _, err := New(t.Context()); err == nil {
		t.Error("New returned no error")
	}
}
