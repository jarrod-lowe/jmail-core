// These are the tests of listContacts, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

type contactAddress struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type contact struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	Addresses []contactAddress `json:"addresses"`
	Labels    []string         `json:"labels"`
}

var noContact = "ct_" + noThread

// ourContacts is how the name of each contact that the tests add starts, so that a run deletes what one before it left behind.
const ourContacts = "Made-up contact "

func contactsOf(t *testing.T) []contact {
	t.Helper()
	reply := loggedIn(t).ListContacts(smoke.CoreListContactsRequest{Acct: madeup.Account})
	reply.Answered()
	fits(t, "listContacts", reply)
	is(t, "list the contacts", reply, http.StatusOK)
	var got struct{ Contacts []contact }
	reply.JSON(&got)
	return got.Contacts
}

// withoutOurContacts deletes those of the tests. A test defers it too, and doesn't leave it to Cleanup, as calls fail by then.
func withoutOurContacts(t *testing.T) {
	t.Helper()
	for _, c := range contactsOf(t) {
		if strings.HasPrefix(c.Name, ourContacts) {
			if reply := deleteContact(t, madeup.Account, c.ID); reply.Status != http.StatusOK && reply.Status != http.StatusNotFound {
				t.Errorf("delete a contact: the status is %d", reply.Status)
			}
		}
	}
}

func contactIn(t *testing.T, what string, reply *deploytest.Reply) contact {
	t.Helper()
	is(t, what, reply, http.StatusOK)
	var got contact
	reply.JSON(&got)
	return got
}

func TestCoreContacts(t *testing.T) {
	label, _, _ := twoLabels(t)
	withoutOurContacts(t)
	defer withoutOurContacts(t)
	key := rand.Text()
	shop := contactIn(t, "add a contact", createContact(t, madeup.Account, key, ourContacts+"1", []string{label.ID}, "@Shop.madeup.example"))
	want := contact{shop.ID, ourContacts + "1", addressesOf("@shop.madeup.example"), []string{label.ID}}
	if !reflect.DeepEqual(shop, want) {
		t.Errorf("the contact is %+v", shop)
	}
	repeat := contactIn(t, "repeat it", createContact(t, madeup.Account, key, ourContacts+"1", []string{label.ID}, "@Shop.madeup.example"))
	if !reflect.DeepEqual(repeat, shop) {
		t.Errorf("a repeat gives %+v", repeat)
	}
	sam := contactIn(t, "add another", createContact(t, madeup.Account, rand.Text(), ourContacts+"2", nil, "sam@shop.madeup.example"))

	belongs(t, "SAM@shop.madeup.example", sam.ID)
	belongs(t, "a@mail.shop.madeup.example", shop.ID)
	belongs(t, "a@evil-shop.madeup.example", "")
	isContacts(t, "another's address", createContact(t, madeup.Account, rand.Text(), ourContacts+"3", nil, "@shop.madeup.example"), shop.ID)

	change := map[string]any{"addresses": addressesOf("@shop.madeup.example", "@store.madeup.example"), "labels": []string{}}
	for range 2 { // a repeat changes nothing
		changed := contactIn(t, "change a contact", changeContact(t, madeup.Account, shop.ID, change))
		if changed.Name != shop.Name || len(changed.Addresses) != 2 || len(changed.Labels) != 0 {
			t.Errorf("the contact is %+v", changed)
		}
	}
	belongs(t, "a@store.madeup.example", shop.ID)

	is(t, "delete a contact", deleteContact(t, madeup.Account, shop.ID), http.StatusOK)
	isNotFound(t, "delete it again", deleteContact(t, madeup.Account, shop.ID))
	belongs(t, "a@store.madeup.example", "")
	if has := func(id string) bool {
		return slices.ContainsFunc(contactsOf(t), func(c contact) bool { return c.ID == id })
	}; has(shop.ID) || !has(sam.ID) {
		t.Error("the deleted contact is listed, or the other isn't")
	}
}

func TestCoreListContactsOfAnotherAccount(t *testing.T) {
	beMember(t)
	reply := loggedIn(t).ListContacts(smoke.CoreListContactsRequest{Acct: madeup.OtherAccount})
	reply.Answered()
	fits(t, "listContacts", reply)
	isNotFound(t, "another account", reply)
}

func TestCoreListContactsNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ListContacts(smoke.CoreListContactsRequest{Acct: madeup.Account})
	})
}
