package smoke_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// The tests can log in with no person there, and get jmail's scope and no other. No call of core takes a login token
// until step 2.3 of docs/design/IMPLEMENTATION-PLAN.md, so the token goes to a server in this test, which looks at it.
// This reads the token and does not check its signature. When the API takes tokens, replace this with calls to it.
//
// No message here may have any of the token in it, as the pipeline's log is public.
func TestTesterGetsATokenWithOurScope(t *testing.T) {
	tester := smoke.PeopleTester(t) // skips the test where test logins are off
	var app struct {
		Pool   string `json:"pool_id"`
		Client string `json:"client_id"`
	}
	if json.Unmarshal([]byte(os.Getenv("RDK_API_PEOPLE_TEST_LOGIN_TESTER")), &app) != nil || app.Pool == "" || app.Client == "" {
		t.Fatal("the pipeline does not say which pool and app the test login is")
	}

	got := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("Authorization")
	}))
	defer server.Close()
	t.Setenv("JMAIL_TOKEN_READER_URL", server.URL)
	deploytest.NewClient(t, "JMAIL_TOKEN_READER_URL").LoggedInAs(tester).WithoutRetry().
		Send(deploytest.Request{Call: "the login", Method: http.MethodGet, Path: "/", Login: true})

	token, found := strings.CutPrefix(<-got, "Bearer ")
	if !found {
		t.Fatal("no token was sent")
	}
	for _, wrong := range wrongWithToken(token, app.Pool, app.Client) {
		t.Error(wrong)
	}
}
