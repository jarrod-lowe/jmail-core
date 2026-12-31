// These are the tests of deleteLabel, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// That it deletes is tested with restoreLabel, as every label that is deleted here is restored.
package smoke_test

import (
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

func deleteLabel(t *testing.T, account, id string) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).DeleteLabel(smoke.CoreDeleteLabelRequest{Acct: account, Label: id})
	reply.Answered()
	fits(t, "deleteLabel", reply)
	return reply
}

func TestCoreDeleteLabelThatIsNotTheCallers(t *testing.T) {
	beMember(t)
	isNotFound(t, "no such label", deleteLabel(t, madeup.Account, noLabel))
	isNotFound(t, "another account", deleteLabel(t, madeup.OtherAccount, noLabel))
}

func TestCoreDeleteLabelNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.DeleteLabel(smoke.CoreDeleteLabelRequest{Acct: madeup.Account, Label: noLabel})
	})
}
