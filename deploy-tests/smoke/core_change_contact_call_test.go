// These are the tests of changeContact, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// TestCoreContacts has the rest.
package smoke_test

import (
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

func changeContact(t *testing.T, account, id string, change map[string]any) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).ChangeContact(smoke.CoreChangeContactRequest{Acct: account, Contact: id, Body: change})
	reply.Answered()
	fits(t, "changeContact", reply)
	return reply
}

func TestCoreChangeContactThatIsNotThere(t *testing.T) {
	beMember(t)
	name := map[string]any{"name": ourContacts}
	isNotFound(t, "no such contact", changeContact(t, madeup.Account, noContact, name))
	isNotFound(t, "another account", changeContact(t, madeup.OtherAccount, noContact, name))
}

func TestCoreChangeContactNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ChangeContact(smoke.CoreChangeContactRequest{Acct: madeup.Account, Contact: noContact, Body: map[string]any{"name": ourContacts}})
	})
}
