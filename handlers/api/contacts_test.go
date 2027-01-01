package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit/committest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/contacts"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

const noContact = "ct_mfrggzdfmztwq2lknnwg23tpob"

// contactCall makes one of the calls for contacts, as the member of a world's account.
func contactCall(t *testing.T, w *threadstest.World, route, contact, key, body string) apitest.Reply {
	t.Helper()
	return contactCallAs(t, newReader(t, w), "a1", route, contact, key, body)
}

func contactCallAs(t *testing.T, caller limits.Limits, account, route, contact, key, body string) apitest.Reply {
	t.Helper()
	path, headers := map[string]string{"acct": account}, map[string]string{}
	if contact != "" {
		path["contact"] = contact
	}
	if key != "" {
		headers["idempotency-key"] = key
	}
	reply := sendHeaders(t, caller, route, path, "", body, claims(), headers)
	apitest.Check(t, map[string]string{
		getContacts: "listContacts", postContact: "createContact", patchContact: "changeContact", removeContact: "deleteContact", postFind: "findContact",
	}[route], reply)
	return reply
}

// emailOf is an address as a client sends it, and as core gives it if it is in its normal form.
func emailOf(value string) string {
	return fmt.Sprintf(`{"kind":%q,"value":%q}`, contacts.Email, value)
}

// newContact adds a contact with this address, and gives its ID.
func newContact(t *testing.T, w *threadstest.World, key, address string) string {
	t.Helper()
	reply := contactCall(t, w, postContact, "", key, `{"addresses":[`+emailOf(address)+`]}`)
	var got calls.Contact
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || reply.Status != http.StatusOK {
		t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
	}
	return string(got.Id)
}

func TestContacts(t *testing.T) {
	w := threadstest.New(t, "a1")
	isReply(t, "no contacts", contactCall(t, w, getContacts, "", "", ""), http.StatusOK, `{"contacts":[]}`)
	sam := newContact(t, w, "k1", "Sam@Home.example")
	samShown := func(rest string) string {
		return `{"addresses":[` + emailOf("sam@home.example") + `],"id":"` + sam + `","labels":[]` + rest + `}`
	}
	label := newLabel(t, w, "k2", "Orders")
	body := `{"name":" A  shop ","addresses":[` + emailOf("@Shop.example") + `,` + emailOf("a@b.example") + `],"labels":["` + label + `"]}`
	made := contactCall(t, w, postContact, "", "k3", body)
	var got calls.Contact
	if err := json.Unmarshal([]byte(made.Body), &got); err != nil {
		t.Fatal(err)
	}
	shop := string(got.Id)
	shown := `{"addresses":[` + emailOf("@shop.example") + `,` + emailOf("a@b.example") + `],"id":"` + shop + `","labels":["` + label + `"],"name":"A shop"}`
	isReply(t, "made", made, http.StatusOK, shown)
	isReply(t, "a repeat", contactCall(t, w, postContact, "", "k3", body), http.StatusOK, shown)
	isReply(t, "both", contactCall(t, w, getContacts, "", "", ""), http.StatusOK, `{"contacts":[`+shown+`,`+samShown("")+`]}`)
	isReply(t, "a key of another request", contactCall(t, w, postContact, "", "k1", body),
		http.StatusConflict, `{"error":{"fields":[{"in":"header","name":"Idempotency-Key"}],"kind":"conflict"}}`)

	taken := `{"error":{"fields":[{"contact":"` + shop + `","in":"body","name":"/addresses/1","why":"taken"}],"kind":"conflict"}}`
	two := `{"addresses":[` + emailOf("sam@home.example") + `,` + emailOf("@SHOP.example") + `]}`
	isReply(t, "another's address", contactCall(t, w, patchContact, sam, "", two), http.StatusConflict, taken)

	find := func(address string) apitest.Reply {
		return contactCall(t, w, postFind, "", "", `{"address":`+emailOf(address)+`}`)
	}
	isReply(t, "find by the domain above", find("You@mail.SHOP.example"), http.StatusOK, `{"contact":`+shown+`}`)
	isReply(t, "find a domain", find("@shop.example"), http.StatusOK, `{"contact":`+shown+`}`)
	isReply(t, "find nobody", find("a@evil-shop.example"), http.StatusOK, `{}`)

	isReply(t, "named", contactCall(t, w, patchContact, sam, "", `{"name":"Sam"}`), http.StatusOK, samShown(`,"name":"Sam"`))
	isReply(t, "no name", contactCall(t, w, patchContact, sam, "", `{"name":""}`), http.StatusOK, samShown(""))

	// As on a thread, a deleted label stays, and the client leaves it out.
	labelCall(t, w, removeLabel, label, "", "")
	isReply(t, "with a deleted label", find("@shop.example"), http.StatusOK, `{"contact":`+shown+`}`)
	shown = strings.Replace(shown, `"`+label+`"`, "", 1)
	isReply(t, "without labels", contactCall(t, w, patchContact, shop, "", `{"labels":[]}`), http.StatusOK, shown)

	isReply(t, "deleted", contactCall(t, w, removeContact, shop, "", ""), http.StatusOK, shown)
	isReply(t, "deleted again", contactCall(t, w, removeContact, shop, "", ""), http.StatusNotFound, noSuch)
	isReply(t, "a repeat after that", contactCall(t, w, postContact, "", "k3", body), http.StatusNotFound, noSuch)
	isReply(t, "changed after that", contactCall(t, w, patchContact, shop, "", `{"name":"x"}`), http.StatusNotFound, noSuch)
	isReply(t, "what is left", contactCall(t, w, getContacts, "", "", ""), http.StatusOK, `{"contacts":[`+samShown("")+`]}`)
}

func TestContactsRefuseWhatIsWrong(t *testing.T) {
	w := threadstest.New(t, "a1")
	sam := newContact(t, w, "k1", "sam@home.example")
	with := func(more string) string { return `{"addresses":[` + emailOf("a@b.example") + `]` + more + `}` }
	eleven := strings.TrimSuffix(strings.Repeat(emailOf("a@b.example")+",", 11), ",")
	wrong := func(at, why string) string {
		return `{"error":{"fields":[{"in":"body","name":"` + at + `","why":"` + why + `"}],"kind":"invalidRequest"}}`
	}
	for name, tc := range map[string]struct{ route, contact, key, body, want string }{
		"make with no key":        {postContact, "", "", with(""), `{"in":"header","name":"Idempotency-Key"}`},
		"make with no addresses":  {postContact, "", "k", `{"name":"x"}`, `"/addresses"`},
		"make with an empty list": {postContact, "", "k", `{"addresses":[]}`, `"/addresses"`},
		"make with too many":      {postContact, "", "k", `{"addresses":[` + eleven + `]}`, `"/addresses"`},
		"make with another kind":  {postContact, "", "k", `{"addresses":[{"kind":"madeup","value":"a@b.example"}]}`, `"/addresses/0/kind"`},
		"make with more":          {postContact, "", "k", with(`,"colour":"red"`), `"in":"body"`},
		"make with no address":    {postContact, "", "k", `{"addresses":[` + emailOf("a b@c.example") + `]}`, wrong("/addresses/0", "malformed")},
		"make with one twice":     {postContact, "", "k", `{"addresses":[` + emailOf("a@b.example") + `,` + emailOf("A@B.example") + `]}`, wrong("/addresses/1", "repeated")},
		"make with an empty name": {postContact, "", "k", with(`,"name":""`), `"/name"`},
		"make with only space":    {postContact, "", "k", with(`,"name":" "`), wrong("/name", "malformed")},
		"make with too long":      {postContact, "", "k", with(`,"name":"` + strings.Repeat("a", 101) + `"`), wrong("/name", "malformed")},
		"make with core's label":  {postContact, "", "k", with(`,"labels":["flagged"]`), `"/labels/0"`},
		"make with no such label": {postContact, "", "k", with(`,"labels":["` + travel + `"]`), wrong("/labels/0", "notThere")},
		"change nothing":          {patchContact, sam, "", `{}`, `"in":"body"`},
		"change to no addresses":  {patchContact, sam, "", `{"addresses":[]}`, `"/addresses"`},
		"change to no such label": {patchContact, sam, "", `{"labels":["` + travel + `"]}`, wrong("/labels/0", "notThere")},
		"change the row beside":   {patchContact, "META", "", `{"name":"x"}`, `{"in":"path","name":"contact"}`},
		"delete the row beside":   {removeContact, "META", "", "", `{"in":"path","name":"contact"}`},
		"find with no address":    {postFind, "", "", `{}`, `"in":"body"`},
		"find what is no address": {postFind, "", "", `{"address":` + emailOf("a@") + `}`, wrong("/address", "malformed")},
		"find by what has no at":  {postFind, "", "", `{"address":` + emailOf("shop.example") + `}`, `"/address/value"`},
		"find another kind":       {postFind, "", "", `{"address":{"kind":"madeup","value":"a@b.example"}}`, `"/address/kind"`},
	} {
		if reply := contactCall(t, w, tc.route, tc.contact, tc.key, tc.body); reply.Status != http.StatusBadRequest || !strings.Contains(reply.Body, tc.want) {
			t.Errorf("%s: the reply is %d %s", name, reply.Status, reply.Body)
		}
	}
	isReply(t, "change no contact", contactCall(t, w, patchContact, noContact, "", `{"name":"x"}`), http.StatusNotFound, noSuch)
	isReply(t, "delete no contact", contactCall(t, w, removeContact, noContact, "", ""), http.StatusNotFound, noSuch)
}

// eachOfContacts is a request of each call that would work.
func eachOfContacts(id string) map[string]struct{ contact, key, body string } {
	return map[string]struct{ contact, key, body string }{
		getContacts: {}, postContact: {"", "new", `{"addresses":[` + emailOf("new@b.example") + `]}`}, patchContact: {id, "", `{"name":"New"}`},
		removeContact: {id, "", ""}, postFind: {"", "", `{"address":` + emailOf("sam@home.example") + `}`},
	}
}

func TestContactsOfOthers(t *testing.T) {
	w := threadstest.New(t, "a1")
	sam := newContact(t, w, "k1", "sam@home.example")
	nobody := &reader{&member{t: t, accounts: []string{"a1"}, noUser: true}, w}
	for route, r := range eachOfContacts(sam) {
		isReply(t, "another account: "+route, contactCallAs(t, newReader(t, w), "a2", route, r.contact, r.key, r.body), http.StatusNotFound, noSuch)
		if route != getContacts && route != postFind { // a change needs a user, for the log
			isReply(t, "nobody's login: "+route, contactCallAs(t, nobody, "a1", route, r.contact, r.key, r.body), http.StatusForbidden, `{"error":{"kind":"forbidden"}}`)
		}
	}
	isReply(t, "after all that", contactCall(t, w, getContacts, "", "", ""), http.StatusOK,
		`{"contacts":[{"addresses":[`+emailOf("sam@home.example")+`],"id":"`+sam+`","labels":[]}]}`)
}

// It isn't a failure of core's. This takes a second, so it tries only one call.
func TestContactsThatLoseToOtherChanges(t *testing.T) {
	table, lose := dynamotest.NewTable(t, dynamotest.Faults{}), false
	w := threadstest.NewOn(t, "a1", dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if lose && r.Operation == "TransactWriteItems" {
			return dynamotest.Cancelled("TransactionConflict")
		}
		return table.Answer(r)
	}))
	sam := newContact(t, w, "k1", "sam@home.example")
	lose = true
	isReply(t, "deleted", contactCall(t, w, removeContact, sam, "", ""), http.StatusConflict, `{"error":{"kind":"conflict"}}`)
}

func TestContactsTellTheListeners(t *testing.T) {
	w := threadstest.New(t, "a1")
	h, heard := newHandler(t), &committest.Heard{}
	h.listeners = func(aws.Config) commit.Listeners { return heard }
	request := calls.CreateContactRequest{Caller: asSubject().Caller, Acct: "a1", IdempotencyKey: "k1", Body: calls.NewContact{
		Addresses: calls.WantedContactAddresses{{Kind: calls.ContactAddressKindEmail, Value: "a@b.example"}},
	}}
	for _, want := range [][]string{{"a1/"}, nil} { // the second is a repeat
		if reply, err := h.CreateContact(t.Context(), request, newReader(t, w)); err != nil {
			t.Fatalf("the reply is %#v, with the error %v", reply, err)
		}
		heard.Expect(t, "a new contact", want...)
	}
}

// All the contacts that an account can have come in one reply, whatever is in them. Nothing takes more room than a <, which an
// address can have in quotes.
func TestEveryContactFitsInOneReply(t *testing.T) {
	if contactProblemStatus, body := contactProblem(contacts.ErrTooMany); contactProblemStatus != http.StatusConflict || body.Error.Kind != calls.ErrorErrorKindOverQuota {
		t.Errorf("one too many is %d %s", contactProblemStatus, body.Error.Kind)
	}
	address := contract.Address{Kind: contacts.Email, Value: `"` + strings.Repeat("<", contacts.LongestAddress-4) + `"@a`}
	if normal, ok := contacts.Normal(address); !ok || normal != address || len(address.Value) != contacts.LongestAddress {
		t.Fatal("no contact can have that address, so this tests nothing")
	}
	all, left := calls.ContactList{}, contacts.MostAddresses
	for i := range contacts.Most {
		c := contacts.Contact{ID: noContact, Name: strings.Repeat("<", contacts.LongestName)}
		for range min(contacts.MostOfOne, left-(contacts.Most-1-i)) { // as many as there can be, and one for each of the others
			c.Addresses = append(c.Addresses, address)
		}
		left -= len(c.Addresses)
		for range contacts.MostLabels {
			c.Labels = append(c.Labels, travel)
		}
		all.Contacts = append(all.Contacts, showContact(c))
	}
	if size := sizeOf(all); left != 0 || size > maxContentReply {
		t.Errorf("they take %d bytes, and %d addresses are left", size, left)
	} else {
		t.Logf("they take %d bytes", size)
	}
}
