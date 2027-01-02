// These are the tests of createContact, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// TestCoreContacts has the rest.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/contacts"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

func addressesOf(values ...string) []contactAddress {
	all := []contactAddress{}
	for _, v := range values {
		all = append(all, contactAddress{contacts.Email, v})
	}
	return all
}

func addingContact(account, key, name string, labels []string, addresses ...string) smoke.CoreCreateContactRequest {
	return smoke.CoreCreateContactRequest{Acct: account, Header: http.Header{"Idempotency-Key": {key}}, Body: map[string]any{
		"name": name, "addresses": addressesOf(addresses...), "labels": append([]string{}, labels...),
	}}
}

func createContact(t *testing.T, account, key, name string, labels []string, addresses ...string) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).CreateContact(addingContact(account, key, name, labels, addresses...))
	reply.Answered()
	fits(t, "createContact", reply)
	return reply
}

// isContacts fails the test unless the reply says that the contact with this ID has the first address.
func isContacts(t *testing.T, what string, reply *deploytest.Reply, id string) {
	t.Helper()
	is(t, what, reply, http.StatusConflict)
	var got struct {
		Error struct {
			Fields []struct{ Name, Why, Contact string }
		}
	}
	reply.JSON(&got)
	if f := got.Error.Fields; len(f) != 1 || f[0].Name != "/addresses/0" || f[0].Why != "taken" || f[0].Contact != id {
		t.Errorf("%s: the reply says %+v", what, f)
	}
}

func TestCoreCreateContactRefusesWhatIsWrong(t *testing.T) {
	beMember(t)
	is(t, "no address", createContact(t, madeup.Account, rand.Text(), ourContacts, nil, "a b@madeup.example"), http.StatusBadRequest)
	is(t, "no such label", createContact(t, madeup.Account, rand.Text(), ourContacts, []string{noLabel}, "a@madeup.example"), http.StatusBadRequest)
	isNotFound(t, "another account", createContact(t, madeup.OtherAccount, rand.Text(), ourContacts, nil, "a@madeup.example"))
}

func TestCoreCreateContactNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.CreateContact(addingContact(madeup.Account, rand.Text(), ourContacts, nil, "a@madeup.example"))
	})
}
