// These are the tests of startup, a call of the API core. The pipeline runs them against each environment
// after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// The caller gets who they are and the account that they are a member of, both with their names, and not the other
// account. What startup says of the inbox is tested with listThreads.
func TestCoreStartupGivesTheCallersAccount(t *testing.T) {
	beMember(t)
	startup(t)
}

// Each place that startup gives has a name in the words, and a list.
func TestCoreStartupGivesThePlaces(t *testing.T) {
	beMember(t)
	places, words := startup(t).Places, wordsIn(t, "en").Core
	can := map[string]bool{}
	for i, p := range places {
		can[p.ID] = p.CanMoveTo
		if p.Icon == "" || p.Order != i+1 || words["label."+p.ID] == "" || p.Tab != "" && words["tab."+p.Tab] == "" {
			t.Errorf("%s has no icon, or no name for it or its tab, or isn't in its order", p.ID)
		}
		inList(t, p.ID, noThread)
	}
	if !can["inbox"] || !can["trash"] || !can["spam"] || !can["day"] || len(can) != len(places) {
		t.Error("the places aren't those that there are")
	}
}

// A login that is ours, and that no user has, gets no further than this. The refusal is core's own. Never let stranger
// call putMadeUpRows, which would give it a user.
func TestCoreStartupRefusesALoginThatIsNobodys(t *testing.T) {
	reply := smoke.Core(t).LoggedInAs(smoke.PeopleStranger(t)).Startup(smoke.CoreStartupRequest{})
	reply.Answered()
	fits(t, "startup", reply)
	if reply.Status != http.StatusForbidden || string(reply.Body) != `{"error":{"kind":"forbidden"}}` {
		t.Errorf("the status is %d, not 403, or the body is not exactly the error shape with the kind forbidden", reply.Status)
	}
}

func TestCoreStartupNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.Startup(smoke.CoreStartupRequest{})
	})
}
