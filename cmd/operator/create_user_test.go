package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/users"
)

const (
	madeUpEmail  = "sam@madeup.example"
	madeUpIssuer = "https://issuer.example/ap-southeast-2_MadeUp"
)

// usersWorld is SSM, Cognito and DynamoDB. The parts of Cognito's answer are its pages.
func usersWorld(t *testing.T, issuer string, pages ...string) (outside, *dynamotest.Table) {
	t.Helper()
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		service, operation, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
		if strings.HasPrefix(service, "DynamoDB") {
			table.ServeHTTP(w, r)
			return
		}
		var in struct{ Name, UserPoolId, Filter, PaginationToken string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch {
		case operation == "GetParameter" && in.Name == "/published/test/jmail-core/login/issuer":
			_, _ = fmt.Fprintf(w, `{"Parameter":{"Value":%q}}`, issuer)
		case operation == "ListUsers" && len(pages) == 0:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"__type":"NotAuthorizedException","message":"`+madeUpEmail+` may not"}`)
		case operation == "ListUsers":
			if in.UserPoolId != "ap-southeast-2_MadeUp" || in.Filter != `email = "`+madeUpEmail+`"` {
				t.Errorf("it asked for %+v", in)
			}
			n := len(in.PaginationToken) // the first has none
			next := ""
			if n+1 < len(pages) {
				next = `,"PaginationToken":"` + strings.Repeat("x", n+1) + `"`
			}
			_, _ = io.WriteString(w, `{"Users":[`+pages[n]+`]`+next+`}`)
		default:
			t.Errorf("it asked for %s", operation)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	cfg := table.Config()
	cfg.BaseEndpoint = &server.URL
	return outside{connect: func(context.Context, string) (aws.Config, error) { return cfg, nil }}, table
}

func person(sub string, enabled bool) string {
	return fmt.Sprintf(`{"Username":%q,"Enabled":%t,"Attributes":[{"Name":"sub","Value":%q}]}`, sub, enabled, sub)
}

func create(more ...string) []string {
	return append([]string{"create-user", "-env", "test", "-name", "Sam Sample", "-login", madeUpEmail}, more...)
}

func TestCreateUser(t *testing.T) {
	o, table := usersWorld(t, madeUpIssuer, "", person("s1", true)) // the first page is empty
	client := dynamodb.NewFromConfig(table.Config())
	login := users.Login{Issuer: madeUpIssuer, Subject: "s1"}
	var first, again strings.Builder
	// As the Makefile does it, with nothing for what isn't given.
	if err := run(t.Context(), create("-account-name", "", "-language", ""), &first, o); err != nil {
		t.Fatal(err)
	}
	user, err := users.Of(t.Context(), client, "jmail-core-test-main", login)
	if err != nil || user.Name != "Sam Sample" {
		t.Errorf("the user is %+v, with the error %v", user, err)
	}
	var settings string
	for _, r := range table.Requests() {
		if r.Operation != "TransactWriteItems" {
			continue
		}
		if r.Body["TransactItems"].([]any)[0].(map[string]any)["Put"].(map[string]any)["TableName"] != "jmail-core-test-main" {
			t.Error("the table is wrong")
		}
		data, _ := json.Marshal(r.Body)
		settings = string(data)
	}
	if !strings.Contains(settings, `"SK":{"S":"META"},"language":{"S":"en"},"name":{"S":"Sam Sample"}`) {
		t.Error("the account hasn't English, and the user's name")
	}
	if strings.Contains(settings, madeUpEmail) {
		t.Error("it stores the address")
	}
	if err := run(t.Context(), create(), &again, o); err != nil {
		t.Fatal(err)
	}
	_, account, _ := strings.Cut(first.String(), "with the account ")
	account = strings.TrimSuffix(account, ".\n")
	if account == "" || !strings.Contains(again.String(), account) || !strings.Contains(again.String(), "Nothing changed") {
		t.Errorf("it says %q, and then %q", first.String(), again.String())
	}
	if strings.Contains(first.String()+again.String(), madeUpEmail) {
		t.Error("it shows the address")
	}
}

func TestCreateUserFails(t *testing.T) {
	for name, tc := range map[string]struct {
		issuer string
		pages  []string
		says   string
	}{
		"nobody has the address":  {madeUpIssuer, []string{""}, "nobody logs in"},
		"two have it":             {madeUpIssuer, []string{person("s1", true), person("s2", true)}, "more than one"},
		"the login is disabled":   {madeUpIssuer, []string{person("s1", false)}, "disabled"},
		"the login has no sub":    {madeUpIssuer, []string{`{"Enabled":true}`}, "sub"},
		"the issuer isn't a pool": {"https://issuer.example/", nil, "which user pool"},
		"Cognito refuses":         {madeUpIssuer, nil, "AWS answered NotAuthorizedException"},
	} {
		t.Run(name, func(t *testing.T) {
			o, table := usersWorld(t, tc.issuer, tc.pages...)
			var out strings.Builder
			err := run(t.Context(), create(), &out, o)
			if err == nil || !strings.Contains(explain(err), tc.says) || strings.Contains(explain(err), madeUpEmail) || out.Len() > 0 {
				t.Errorf("the error is %v, and it says %q", err, out.String())
			}
			if n := len(table.Requests()); n != 0 {
				t.Errorf("it made %d requests to DynamoDB", n)
			}
		})
	}
}

func TestCreateUserRefusesWrongInput(t *testing.T) {
	for name, more := range map[string][]string{
		"no name":                   {"-name", ""},
		"spaces around the name":    {"-name", " Sam"},
		"a bad account name":        {"-account-name", "a\nb"},
		"not a language":            {"-language", "en_NZ"},
		"no address":                {"-login", ""},
		"not an address":            {"-login", "sam"},
		"a quote in the address":    {"-login", `sam" or "@madeup.example`},
		"a backslash in it":         {"-login", `sam\@madeup.example`},
		"spaces around the address": {"-login", " " + madeUpEmail},
	} {
		t.Run(name, func(t *testing.T) {
			if err := run(t.Context(), create(more...), &strings.Builder{}, noLogin(t)); err == nil {
				t.Error("there is no error")
			}
		})
	}
}
