// These are the tests of deleteContact, a call of the API core. The pipeline runs them against each environment after it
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

func deleteContact(t *testing.T, account, id string) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).DeleteContact(smoke.CoreDeleteContactRequest{Acct: account, Contact: id})
	reply.Answered()
	fits(t, "deleteContact", reply)
	return reply
}

func TestCoreDeleteContactThatIsNotThere(t *testing.T) {
	beMember(t)
	isNotFound(t, "no such contact", deleteContact(t, madeup.Account, noContact))
	isNotFound(t, "another account", deleteContact(t, madeup.OtherAccount, noContact))
}

func TestCoreDeleteContactNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.DeleteContact(smoke.CoreDeleteContactRequest{Acct: madeup.Account, Contact: noContact})
	})
}
