// These are the tests of changeRule, a call of the API core. The pipeline runs them against each environment after it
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

func changeRule(t *testing.T, account, id string, change map[string]any) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).ChangeRule(smoke.CoreChangeRuleRequest{Acct: account, Rule: id, Body: change})
	reply.Answered()
	fits(t, "changeRule", reply)
	return reply
}

func TestCoreChangeRuleThatIsNotThere(t *testing.T) {
	beMember(t)
	withoutOurs(t)
	off := map[string]any{"enabled": false}
	isNotFound(t, "no such rule", changeRule(t, madeup.Account, ourRule, off))
	isNotFound(t, "a rule after everything", changeRule(t, madeup.Account, "no-place", off))
	isNotFound(t, "another account", changeRule(t, madeup.OtherAccount, ourRule, off))
}

func TestCoreChangeRuleNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ChangeRule(smoke.CoreChangeRuleRequest{Acct: madeup.Account, Rule: ourRule, Body: map[string]any{"enabled": false}})
	})
}
