package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// loggedIn is the API for the test login tester. It signs the calls that take a signature. It skips the test in prod,
// which has no test logins.
func loggedIn(t *testing.T) smoke.CoreClient {
	t.Helper()
	return smoke.Core(t).LoggedInAs(smoke.PeopleTester(t))
}

// needsOurLogin tries a call with no token, and with one that lacks jmail's scope. AWS has to refuse both, so that the
// function never gets them. A login for tests gives no ID token, which has no scope either: handlers/api tests that.
func needsOurLogin(t *testing.T, call func(smoke.CoreClient) *deploytest.Reply) {
	t.Helper()
	refused := func(t *testing.T, client smoke.CoreClient, status int) {
		t.Helper()
		reply := call(client)
		reply.Refused()
		if reply.Status != status {
			t.Errorf("the status is %d, not %d", reply.Status, status)
		}
	}
	t.Run("no token", func(t *testing.T) { refused(t, smoke.Core(t).Unsigned(), http.StatusUnauthorized) })
	t.Run("a token without the scope", func(t *testing.T) {
		refused(t, smoke.Core(t).LoggedInAs(smoke.PeopleOutsider(t)).WithoutRetry(), http.StatusForbidden)
	})
}
