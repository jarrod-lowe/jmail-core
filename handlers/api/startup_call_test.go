package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// member is a caller with these accounts. The credentials for each reach that account's rows only, as AWS
// would have it.
type member struct {
	t        *testing.T
	accounts []string
	open     bool // the limit is broken, and lets everything through
	broken   bool // DynamoDB is down
	servers  []*dynamotest.Server
}

func (m *member) Accounts() []string { return m.accounts }

func (m *member) OneAccount(_ context.Context, id string) (aws.Config, error) {
	if !m.open && !slices.Contains(m.accounts, id) {
		return aws.Config{}, limits.ErrRefused
	}
	server := dynamotest.New(m.t, func(r dynamotest.Request) (int, string) {
		if m.broken {
			return http.StatusInternalServerError, `{"__type":"InternalServerError"}`
		}
		if !m.open && !strings.HasPrefix(partition(r), "A#"+id+"#") {
			return dynamotest.Denied()
		}
		if r.Operation == "GetItem" {
			return http.StatusOK, `{"Item":{"PK":{"S":"x"},"SK":{"S":"META"},"language":{"S":"en"}}}`
		}
		return http.StatusOK, `{"Items":[],"Count":0}`
	})
	m.servers = append(m.servers, server)
	return server.Config(), nil
}

// partition is the partition key that a request is for, or nothing for a scan.
func partition(r dynamotest.Request) string {
	value := r.Body["ExpressionAttributeValues"]
	name := ":pk"
	if r.Operation == "GetItem" {
		value, name = r.Body["Key"], "PK"
	}
	values, _ := value.(map[string]any)
	key, _ := values[name].(map[string]any)
	text, _ := key["S"].(string)
	return text
}

func newHandler(t *testing.T) *Handler {
	t.Helper()
	t.Setenv("MAIN_TABLE_NAME", "jmail-core-test-main")
	handler, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func TestStartupGivesEachAccountWithItsOwnCredentials(t *testing.T) {
	caller := &member{t: t, accounts: []string{"a1", "a2"}}
	reply, err := newHandler(t).Startup(t.Context(), calls.StartupRequest{}, caller)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reply.(calls.Startup200)
	want := []calls.Account{{Id: "a1", Language: "en"}, {Id: "a2", Language: "en"}}
	if !ok || !slices.Equal(got.Body.Accounts, want) {
		t.Errorf("the reply is %#v", reply)
	}
	for i, id := range caller.accounts {
		requests := caller.servers[i].Requests()
		if len(requests) != 1 || partition(requests[0]) != "A#"+id+"#STATE" || requests[0].Body["TableName"] != "jmail-core-test-main" {
			t.Errorf("the credentials for %s were used for %v", id, requests)
		}
	}
}

func TestStartupRefusesACallerWithNoAccount(t *testing.T) {
	reply, err := newHandler(t).Startup(t.Context(), calls.StartupRequest{}, &member{t: t})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reply.(calls.Startup403); !ok || got.Body.Error.Kind != "forbidden" {
		t.Errorf("the reply is %#v", reply)
	}
	apitest.Check(t, "startup", apitest.Returned(t, reply))
}

func TestStartupFailsIfTheRowsCannotBeRead(t *testing.T) {
	caller := &member{t: t, accounts: []string{"a1"}, broken: true}
	if reply, err := newHandler(t).Startup(t.Context(), calls.StartupRequest{}, caller); err == nil {
		t.Errorf("the reply is %#v, and no error", reply)
	}
}

func TestCheckLimits(t *testing.T) {
	const allowed, refused, failed = calls.OutcomeAllowed, calls.OutcomeRefused, calls.OutcomeFailed
	for name, tc := range map[string]struct {
		caller member
		want   calls.LimitChecks
	}{
		"the limit holds": {
			member{accounts: []string{"a1"}},
			calls.LimitChecks{OwnRows: allowed, OtherAccount: refused, Directory: refused, Scan: refused, OtherMembership: refused},
		},
		"the limit lets everything through": {
			member{accounts: []string{"a1"}, open: true},
			calls.LimitChecks{OwnRows: allowed, OtherAccount: allowed, Directory: allowed, Scan: allowed, OtherMembership: allowed},
		},
		"an error of another kind is not a refusal": {
			member{accounts: []string{"a1"}, broken: true},
			calls.LimitChecks{OwnRows: failed, OtherAccount: failed, Directory: failed, Scan: failed, OtherMembership: refused},
		},
	} {
		t.Run(name, func(t *testing.T) {
			tc.caller.t = t
			request := calls.CheckLimitsRequest{Caller: httpapi.Caller{Role: "tester"}}
			reply, err := newHandler(t).CheckLimits(t.Context(), request, &tc.caller)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := reply.(calls.CheckLimits200); !ok || got.Body != tc.want {
				t.Errorf("the reply is %#v", reply)
			}
			apitest.Check(t, "checkLimits", apitest.Returned(t, reply))
			var asked []string
			for _, r := range tc.caller.servers[0].Requests() {
				asked = append(asked, r.Operation+" "+partition(r))
			}
			want := []string{"GetItem A#a1#STATE", "GetItem A#madeup2#STATE", "Query LOGIN#iam#tester", "Scan "}
			if !slices.Equal(asked, want) {
				t.Errorf("it asked for %q, not %q", asked, want)
			}
		})
	}
}

func TestCheckLimitsRefusesACallerWithNoAccount(t *testing.T) {
	reply, err := newHandler(t).CheckLimits(t.Context(), calls.CheckLimitsRequest{}, &member{t: t})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reply.(calls.CheckLimits403); !ok || got.Body.Error.Kind != "forbidden" {
		t.Errorf("the reply is %#v", reply)
	}
	apitest.Check(t, "checkLimits", apitest.Returned(t, reply))
}
