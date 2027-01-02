// These are the tests of checkLimits, a call of the API core. The pipeline runs them against each
// environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// AWS refuses the credentials for one account everything but that account's rows, files and search index. Never remove
// this test: it is what shows that a mistake in the code can't give one person another's mail.
func TestCoreCheckLimitsKeepsAccountsApart(t *testing.T) {
	beMember(t)
	// It adds the file that this check tries to read, if there is none.
	if reply := checkAccountLimits(t, madeup.OtherAccount); reply.Status != http.StatusOK {
		t.Fatalf("the status of checkAccountLimits is %d, not 200", reply.Status)
	}
	reply := loggedIn(t).CheckLimits(smoke.CoreCheckLimitsRequest{})
	reply.Answered()
	fits(t, "checkLimits", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	var got map[string]string
	reply.JSON(&got)
	for try, want := range map[string]string{
		// Without these three, a refusal of the others would prove nothing.
		"ownRows":          "allowed",
		"ownFilesListed":   "allowed",
		"ownIndexSearched": "allowed", // also while it has no index

		"otherFileAdded":     "refused",
		"otherFileRead":      "refused",
		"otherFilesListed":   "refused",
		"otherIndexSearched": "refused",
		"otherAccount":       "refused",
		"directory":          "refused",
		"scan":               "refused",
		"otherMembership":    "refused",
	} {
		if got[try] != want {
			t.Errorf("%s was %q, not %q", try, got[try], want)
		}
	}
}

func TestCoreCheckLimitsNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.CheckLimits(smoke.CoreCheckLimitsRequest{})
	})
}
