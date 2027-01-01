package madeuprows

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/made-up-rows"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

// caller gives the credentials of one limit only, so that a call that asks for the other's fails.
type caller struct{ madeUp, browser *aws.Config }

func (c caller) MadeUp(context.Context) (aws.Config, error)  { return only(c.madeUp) }
func (c caller) Browser(context.Context) (aws.Config, error) { return only(c.browser) }

func only(config *aws.Config) (aws.Config, error) {
	if config == nil {
		return aws.Config{}, errors.New("this limit isn't the call's")
	}
	return *config, nil
}

// tester is the login of the tests: an app that logs in as itself.
var tester = httpapi.Login{Issuer: "https://issuer.example/pool", Subject: "app", Client: "app"}

func newHandler(t *testing.T) *Handler {
	t.Helper()
	t.Setenv("MAIN_TABLE_NAME", "jmail-core-test-main")
	handler, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func put(t *testing.T, server *dynamotest.Server, login httpapi.Login) (calls.PutMadeUpRowsReply, error) {
	t.Helper()
	config := server.Config()
	return newHandler(t).PutMadeUpRows(t.Context(), calls.PutMadeUpRowsRequest{Caller: login}, caller{madeUp: &config})
}

func putBrowser(t *testing.T, server *dynamotest.Server, login httpapi.Login) (calls.PutBrowserRowsReply, error) {
	t.Helper()
	config := server.Config()
	return newHandler(t).PutBrowserRows(t.Context(), calls.PutBrowserRowsRequest{Caller: login}, caller{browser: &config})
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
	wrote(t, server,
		`{"PK":{"S":"LOGIN#https://issuer.example/pool#app"},"SK":{"S":"META"},"name":{"S":"Sam Sample"},"user":{"S":"madeupuser"}}`,
		`{"PK":{"S":"LOGIN#https://issuer.example/pool#app"},"SK":{"S":"ACCT#madeup1"}}`,
		`{"PK":{"S":"USER#madeupuser"},"SK":{"S":"META"},"name":{"S":"Sam Sample"}}`,
		`{"PK":{"S":"USER#madeupuser"},"SK":{"S":"ACCT#madeup1"},"role":{"S":"owner"}}`,
		`{"PK":{"S":"LOGIN#https://issuer.example/pool#app"},"SK":{"S":"ACCT#madeup4"}}`,
		`{"PK":{"S":"USER#madeupuser"},"SK":{"S":"ACCT#madeup4"},"role":{"S":"owner"}}`,
		`{"PK":{"S":"A#madeup4#STATE"},"SK":{"S":"META"},"language":{"S":"en"},"name":{"S":"Search proof"}}`,
		`{"PK":{"S":"ADDR#madeup#proof@madeup.example"},"SK":{"S":"META"},"account":{"S":"madeup4"}}`,
		`{"PK":{"S":"A#madeup4#OWN"},"SK":{"S":"madeup#proof@madeup.example"}}`,
		`{"PK":{"S":"USER#madeupuser"},"SK":{"S":"LOGIN#https://issuer.example/pool#app"}}`,
		`{"PK":{"S":"A#madeup1#STATE"},"SK":{"S":"META"},"language":{"S":"en"},"name":{"S":"Made up"}}`,
		`{"PK":{"S":"A#madeup2#STATE"},"SK":{"S":"META"},"language":{"S":"en"},"name":{"S":"Also made up"}}`,
		`{"PK":{"S":"ADDR#madeup#someone@madeup.example"},"SK":{"S":"META"},"account":{"S":"madeup1"}}`,
		`{"PK":{"S":"A#madeup1#OWN"},"SK":{"S":"madeup#someone@madeup.example"}}`,
		`{"PK":{"S":"ADDR#madeup#*@madeup.example"},"SK":{"S":"META"},"account":{"S":"madeup2"}}`,
		`{"PK":{"S":"A#madeup2#OWN"},"SK":{"S":"madeup#*@madeup.example"}}`,
	)
}

// The browser tests' rows have none of the other tests' accounts or user in them.
func TestPutBrowserRowsWritesThemTogether(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return http.StatusOK, `{}` })
	reply, err := putBrowser(t, server, tester)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reply.(calls.PutBrowserRows204); !ok {
		t.Errorf("the reply is %#v", reply)
	}
	wrote(t, server,
		`{"PK":{"S":"LOGIN#https://issuer.example/pool#app"},"SK":{"S":"META"},"name":{"S":"Billie Browser"},"user":{"S":"madeupbrowser"}}`,
		`{"PK":{"S":"LOGIN#https://issuer.example/pool#app"},"SK":{"S":"ACCT#madeup3"}}`,
		`{"PK":{"S":"USER#madeupbrowser"},"SK":{"S":"META"},"name":{"S":"Billie Browser"}}`,
		`{"PK":{"S":"USER#madeupbrowser"},"SK":{"S":"ACCT#madeup3"},"role":{"S":"owner"}}`,
		`{"PK":{"S":"USER#madeupbrowser"},"SK":{"S":"LOGIN#https://issuer.example/pool#app"}}`,
		`{"PK":{"S":"A#madeup3#STATE"},"SK":{"S":"META"},"language":{"S":"en"},"name":{"S":"Browser tests"}}`,
		`{"PK":{"S":"ADDR#madeup#browser@madeup.example"},"SK":{"S":"META"},"account":{"S":"madeup3"}}`,
		`{"PK":{"S":"A#madeup3#OWN"},"SK":{"S":"madeup#browser@madeup.example"}}`,
	)
}

// wrote fails the test unless the handler wrote exactly these rows, in one transaction.
func wrote(t *testing.T, server *dynamotest.Server, items ...string) {
	t.Helper()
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
	for _, item := range items {
		want = append(want, `{"Put":{"Item":`+item+`,"TableName":"jmail-core-test-main"}}`)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("it wrote\n%s\nnot\n%s", got, want)
	}
}

func TestEveryCallsReply(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return http.StatusOK, `{}` })
	reply, err := put(t, server, tester)
	if err != nil {
		t.Fatal(err)
	}
	browser, err := putBrowser(t, server, tester)
	if err != nil {
		t.Fatal(err)
	}
	apitest.EveryCall(t, "made-up-rows", map[string]apitest.Reply{
		"putMadeUpRows": apitest.Returned(t, reply), "putBrowserRows": apitest.Returned(t, browser),
	})
}

// Else a person could make themselves a member of an account.
func TestBothCallsRefusePeople(t *testing.T) {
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
			browser, err := putBrowser(t, server, login)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := browser.(calls.PutBrowserRows403); !ok || got.Body.Error.Kind != "forbidden" {
				t.Errorf("the browser tests' reply is %#v", browser)
			}
			apitest.Check(t, "putBrowserRows", apitest.Returned(t, browser))
			if n := len(server.Requests()); n != 0 {
				t.Errorf("it made %d requests to DynamoDB", n)
			}
		})
	}
}

func TestBothCallsFailIfAWSRefuses(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() })
	if reply, err := put(t, server, tester); err == nil {
		t.Errorf("the reply is %#v, and no error", reply)
	}
	if reply, err := putBrowser(t, server, tester); err == nil {
		t.Errorf("the browser tests' reply is %#v, and no error", reply)
	}
}

func TestNewNeedsTheTableName(t *testing.T) {
	t.Setenv("MAIN_TABLE_NAME", "")
	if _, err := New(t.Context()); err == nil {
		t.Error("New returned no error")
	}
}
