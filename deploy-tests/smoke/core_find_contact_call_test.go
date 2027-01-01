// These are the tests of findContact, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// TestCoreContacts has the rest.
package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

func finding(account, address string) smoke.CoreFindContactRequest {
	return smoke.CoreFindContactRequest{Acct: account, Body: map[string]any{"address": addressesOf(address)[0]}}
}

func findContact(t *testing.T, account, address string) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).FindContact(finding(account, address))
	reply.Answered()
	fits(t, "findContact", reply)
	return reply
}

// belongs fails the test unless the address belongs to the contact with this ID, or to none if there is no ID.
func belongs(t *testing.T, address, id string) {
	t.Helper()
	reply := findContact(t, madeup.Account, address)
	is(t, "find a contact", reply, http.StatusOK)
	var got struct{ Contact contact }
	reply.JSON(&got)
	if got.Contact.ID != id {
		t.Errorf("%s belongs to %q, not to %q", address, got.Contact.ID, id)
	}
}

func TestCoreFindContactRefusesWhatIsWrong(t *testing.T) {
	beMember(t)
	is(t, "no address", findContact(t, madeup.Account, "a@"), http.StatusBadRequest)
	isNotFound(t, "another account", findContact(t, madeup.OtherAccount, "a@madeup.example"))
}

func TestCoreFindContactNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.FindContact(finding(madeup.Account, "a@madeup.example"))
	})
}
