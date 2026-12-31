// These are the tests of deleteRule, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// TestCoreRulesOfItsOwn has the rest.
package smoke_test

import (
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

func deleteRule(t *testing.T, account, id string) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).DeleteRule(smoke.CoreDeleteRuleRequest{Acct: account, Rule: id})
	reply.Answered()
	fits(t, "deleteRule", reply)
	return reply
}

func TestCoreDeleteRuleThatIsNotThere(t *testing.T) {
	beMember(t)
	isNotFound(t, "a rule after everything", deleteRule(t, madeup.Account, "no-place"))
	isNotFound(t, "another account", deleteRule(t, madeup.OtherAccount, ourRule))
}

func TestCoreDeleteRuleNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.DeleteRule(smoke.CoreDeleteRuleRequest{Acct: madeup.Account, Rule: ourRule})
	})
}
