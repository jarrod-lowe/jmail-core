// These are the tests of listRules, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// listRules sends the call with this client. The definition in rdk/smoke.yaml doesn't name it yet, so rdk makes no method for
// it.
func listRules(client deploytest.Client, account string) *deploytest.Reply {
	return client.Send(deploytest.Request{
		Call: "listRules", Method: http.MethodGet, Path: "/v1/accounts/{acct}/rules", Variables: map[string]string{"acct": account}, Login: true,
	})
}

func plainClient(t *testing.T) deploytest.Client {
	t.Helper()
	return deploytest.NewClient(t, "RDK_API_CORE_URL")
}

// Mail that arrived has given the made-up account its copy, so this reads what is stored.
func TestCoreListRules(t *testing.T) {
	beMember(t)
	beType(t)
	arrives(t, "made-up-"+rand.Text(), "", time.Now().UTC(), map[string]any{"suspect": false})
	client := plainClient(t).LoggedInAs(smoke.PeopleTester(t))
	reply := listRules(client, madeup.Account)
	reply.Answered()
	fits(t, "listRules", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	var got struct {
		Lists []struct {
			When  string
			Rules []struct{ ID string }
		}
		AfterEverything []struct{ ID string }
	}
	reply.JSON(&got)
	if len(got.Lists) != 1 || got.Lists[0].When != "message.arrives" || len(got.Lists[0].Rules) == 0 || len(got.AfterEverything) == 0 {
		t.Error("there are no rules for a message that arrives, or none after everything")
	}

	other := listRules(client, madeup.OtherAccount)
	other.Answered()
	fits(t, "listRules", other)
	isNotFound(t, "another account", other)
}

func TestCoreListRulesNeedsOurLogin(t *testing.T) {
	for name, c := range map[string]struct {
		client func(*testing.T) deploytest.Client
		status int
	}{
		"no token": {func(t *testing.T) deploytest.Client { return plainClient(t).Unsigned() }, http.StatusUnauthorized},
		"a token without the scope": {func(t *testing.T) deploytest.Client {
			return plainClient(t).LoggedInAs(smoke.PeopleOutsider(t)).WithoutRetry()
		}, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			reply := listRules(c.client(t), madeup.Account)
			reply.Refused()
			if reply.Status != c.status {
				t.Errorf("the status is %d, not %d", reply.Status, c.status)
			}
		})
	}
}
