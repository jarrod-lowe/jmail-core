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

// Mail that arrived has given the made-up account its copy, so this reads what is stored.
func TestCoreListRules(t *testing.T) {
	beMember(t)
	beType(t)
	arrives(t, "made-up-"+rand.Text(), "", time.Now().UTC(), map[string]any{"suspect": false})
	client := loggedIn(t)
	reply := client.ListRules(smoke.CoreListRulesRequest{Acct: madeup.Account})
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
	if len(got.Lists) != 4 || got.Lists[3].When != "thread.moved" || got.Lists[2].When != "time.comes" || got.Lists[1].When != "message.saved" ||
		got.Lists[0].When != "message.arrives" || len(got.Lists[0].Rules) == 0 || len(got.AfterEverything) == 0 {
		t.Error("there are no rules for a message that arrives, or none after everything")
	}

	other := client.ListRules(smoke.CoreListRulesRequest{Acct: madeup.OtherAccount})
	other.Answered()
	fits(t, "listRules", other)
	isNotFound(t, "another account", other)
}

func TestCoreListRulesNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ListRules(smoke.CoreListRulesRequest{Acct: madeup.Account})
	})
}
