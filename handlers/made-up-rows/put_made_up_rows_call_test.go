package madeuprows

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/made-up-rows"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

type caller struct{ config aws.Config }

func (c caller) MadeUp(context.Context) (aws.Config, error) { return c.config, nil }

// tester is the login of the tests: an app that logs in as itself.
var tester = httpapi.Login{Issuer: "https://issuer.example/pool", Subject: "app", Client: "app"}

func put(t *testing.T, server *dynamotest.Server, login httpapi.Login) (calls.PutMadeUpRowsReply, error) {
	t.Helper()
	t.Setenv("MAIN_TABLE_NAME", "jmail-core-test-main")
	handler, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	request := calls.PutMadeUpRowsRequest{Caller: login}
	return handler.PutMadeUpRows(t.Context(), request, caller{server.Config()})
}

func TestPutMadeUpRowsWritesThemTogether(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return http.StatusOK, `{}` })
	reply, err := put(t, server, tester)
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
	writes, _ := requests[0].Body["TransactItems"].([]any)
	got := make([]string, len(writes))
	for i, write := range writes {
		text, err := json.Marshal(write)
		if err != nil {
			t.Fatal(err)
		}
		got[i] = string(text)
	}
	var want []string
	for _, item := range []string{
		`{"PK":{"S":"LOGIN#https://issuer.example/pool#app"},"SK":{"S":"META"},"name":{"S":"Sam Sample"},"user":{"S":"madeupuser"}}`,
		`{"PK":{"S":"LOGIN#https://issuer.example/pool#app"},"SK":{"S":"ACCT#madeup1"}}`,
		`{"PK":{"S":"USER#madeupuser"},"SK":{"S":"META"},"name":{"S":"Sam Sample"}}`,
		`{"PK":{"S":"USER#madeupuser"},"SK":{"S":"ACCT#madeup1"},"role":{"S":"owner"}}`,
		`{"PK":{"S":"USER#madeupuser"},"SK":{"S":"LOGIN#https://issuer.example/pool#app"}}`,
		`{"PK":{"S":"A#madeup1#STATE"},"SK":{"S":"META"},"language":{"S":"en"},"name":{"S":"Made up"}}`,
		`{"PK":{"S":"A#madeup2#STATE"},"SK":{"S":"META"},"language":{"S":"en"},"name":{"S":"Also made up"}}`,
		`{"PK":{"S":"ADDR#madeup#someone@madeup.example"},"SK":{"S":"META"},"account":{"S":"madeup1"}}`,
		`{"PK":{"S":"A#madeup1#OWN"},"SK":{"S":"madeup#someone@madeup.example"}}`,
		`{"PK":{"S":"ADDR#madeup#*@madeup.example"},"SK":{"S":"META"},"account":{"S":"madeup2"}}`,
		`{"PK":{"S":"A#madeup2#OWN"},"SK":{"S":"madeup#*@madeup.example"}}`,
	} {
		want = append(want, `{"Put":{"Item":`+item+`,"TableName":"jmail-core-test-main"}}`)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("it wrote\n%s\nnot\n%s", got, want)
	}
}

func TestEveryCallsReply(t *testing.T) {
	reply, err := put(t, dynamotest.New(t, func(dynamotest.Request) (int, string) { return http.StatusOK, `{}` }), tester)
	if err != nil {
		t.Fatal(err)
	}
	apitest.EveryCall(t, "made-up-rows", map[string]apitest.Reply{"putMadeUpRows": apitest.Returned(t, reply)})
}

// Else a person could make themselves a member of an account.
func TestPutMadeUpRowsRefusesPeople(t *testing.T) {
	for name, login := range map[string]httpapi.Login{
		"a person":        {Issuer: tester.Issuer, Subject: "person", Client: "app"},
		"nobody":          {Issuer: tester.Issuer},
		"without the app": {Issuer: tester.Issuer, Subject: "person"},
	} {
		t.Run(name, func(t *testing.T) {
			server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return http.StatusOK, `{}` })
			reply, err := put(t, server, login)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := reply.(calls.PutMadeUpRows403); !ok || got.Body.Error.Kind != "forbidden" {
				t.Errorf("the reply is %#v", reply)
			}
			apitest.Check(t, "putMadeUpRows", apitest.Returned(t, reply))
			if n := len(server.Requests()); n != 0 {
				t.Errorf("it made %d requests to DynamoDB", n)
			}
		})
	}
}

func TestPutMadeUpRowsFailsIfAWSRefuses(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() })
	if reply, err := put(t, server, tester); err == nil {
		t.Errorf("the reply is %#v, and no error", reply)
	}
}

func TestNewNeedsTheTableName(t *testing.T) {
	t.Setenv("MAIN_TABLE_NAME", "")
	if _, err := New(t.Context()); err == nil {
		t.Error("New returned no error")
	}
}
