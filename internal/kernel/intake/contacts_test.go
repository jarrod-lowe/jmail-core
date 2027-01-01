package intake

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/contacts"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
)

func (w *world) contacts() *contacts.Changer {
	return contacts.New(dynamodb.NewFromConfig(w.aws.Config()), "main", "a1", "u1", commit.Nobody)
}

// knows adds a contact with these labels and this address, and gives its ID.
func (w *world) knows(address string, labels ...string) string {
	w.Helper()
	c, err := w.contacts().Create(w.Context(), "contact "+address, contacts.Contact{
		Name: "Somebody", Addresses: []contract.Address{{Kind: contacts.Email, Value: address}}, Labels: labels,
	})
	w.must(err)
	return c.ID
}

// from is the nth message, from this address and in no conversation.
func from(t *testing.T, n int, address string) *message {
	t.Helper()
	m := said(t, n, "somebody")
	m.envelope.Participants[0].Address.Value = address
	m.envelope.Threading.Joins = nil
	return m
}

func runs(module string, args map[string]any) ownrules.Step {
	return ownrules.Step{Run: module, Args: args}
}

// The done-when of step 6.21: a new shop that is given a label is picked up by a rule that doesn't change.
func TestARuleThatGoesByALabelOnAContact(t *testing.T) {
	w := newWorld(t)
	labels := w.makes(2)
	shops, other := labels[0], labels[1]
	_, err := w.ruleChanger().Create(t.Context(), "orders", ownrules.Rule{ID: "orders", When: ownrules.Arrives, Name: "Orders", Steps: []ownrules.Step{
		runs("message", map[string]any{"message": ref("trigger.message")}),
		runs("contacts", map[string]any{"address": ref("message.from")}),
		{If: []any{"contacts.labels", "contains", []any{id(shops)}}},
		{Do: "labelThread", Args: map[string]any{"thread": ref("message.thread"), "label": id(shops)}},
	}}, ownrules.Position{Before: "answers"})
	w.must(err)
	n := 0
	arrives := func(what, address string, sure contract.Verified, caught bool) {
		t.Helper()
		m := from(t, n, address)
		m.envelope.SenderVerified = sure
		n++
		_, got := w.stores(m)
		if _, on := by(w.rowOf(got.ThreadID))[shops]; on != caught {
			t.Errorf("%s: it is caught is %v", what, on)
		}
	}
	arrives("a shop that is no contact", "news@mail.shop.example", contract.VerifiedYes, false)
	w.knows("@shop.example", shops)
	arrives("its next message", "news@mail.shop.example", contract.VerifiedYes, true)
	arrives("from the domain itself", "news@shop.example", contract.VerifiedYes, true)
	arrives("from a domain that only ends like it", "news@evil-shop.example", contract.VerifiedYes, false)
	arrives("from somebody who only says so", "news@shop.example", contract.VerifiedNo, false)

	w.knows("boss@shop.example", other)
	arrives("from somebody there with a contact of their own", "boss@shop.example", contract.VerifiedYes, false)
	arrives("from somebody else there", "news@shop.example", contract.VerifiedYes, true)
}

// "Built-in modules" in MODULES.md says what contacts gives.
func TestWhatContactsGives(t *testing.T) {
	w := newWorld(t)
	all := slices.Sorted(slices.Values(w.makes(3))) // as a contact has them
	ana, shop := w.knows("ana@madeup.example", all[0], all[1]), w.knows("@shop.example", all[1], all[2])
	w.knows("plain@madeup.example")
	label := func(ids ...string) []any {
		list := []any{}
		for _, one := range ids {
			list = append(list, rules.ID(one))
		}
		return list
	}
	many := []any{}
	for i := range 1000 {
		many = append(many, "p"+strconv.Itoa(i)+"@shop.example")
	}
	for what, c := range map[string]struct {
		address any
		want    rules.Values
	}{
		"one":                   {"ana@madeup.example", rules.Values{"id": ana, "count": 1.0, "labels": label(all[:2]...)}},
		"one as a person types": {"Ana@MadeUp.example", rules.Values{"id": ana, "count": 1.0, "labels": label(all[:2]...)}},
		"nobody":                {"ben@madeup.example", rules.Values{"count": 0.0, "labels": label()}},
		"no address":            {"somebody", rules.Values{"count": 0.0, "labels": label()}},
		"a list":                {[]any{"ana@madeup.example", "ben@madeup.example", "x@shop.example"}, rules.Values{"count": 2.0, "labels": label(all...)}},
		"two of one contact":    {[]any{"x@shop.example", "y@a.shop.example"}, rules.Values{"id": shop, "count": 1.0, "labels": label(all[1:]...)}},
		"an empty list":         {[]any{}, rules.Values{"count": 0.0, "labels": label()}},
		"the most recipients":   {many, rules.Values{"id": shop, "count": 1.0, "labels": label(all[1:]...)}},
		"no text":               {7.0, nil},
	} {
		var got rules.Values
		w.must(commit.New(dynamodb.NewFromConfig(w.aws.Config()), "main", "a1", commit.Nobody).Do(t.Context(), func(ctx context.Context, tx *commit.Tx) (err error) {
			got, err = (&placing{delivery: &delivery{Intake: w.intake}, tx: tx}).OfContacts(ctx, rules.Values{"address": c.address})
			return err
		}))
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: it gives %v, and not %v", what, got, c.want)
		}
	}
}

// A message can go to as many as the contract allows, and the reads for the contacts are no part of what the commit checks.
func TestAMessageToAThousandPeople(t *testing.T) {
	w := newWorld(t)
	label := w.makes(1)[0]
	w.knows("@d999.example", label)
	given := gives(t, "contacts")
	w.has(joining("all", rules.Step{Run: "message", Args: map[string]any{"message": ref("trigger.message")}},
		rules.Step{Run: "contacts", Args: map[string]any{"address": ref("message.to")}},
		rules.Step{If: []any{"contacts.labels", "contains", []any{id(label)}}}, putsOn(id(label))))
	m := said(t, 0, "ana")
	m.envelope.Participants = m.envelope.Participants[:1]
	for i := range 999 {
		one := someone(contract.RoleTo, "p")
		one.Address.Value = fmt.Sprintf("p%d@%s.d%d.example", i, strings.Repeat("a.", 50)+"a", i+1)
		m.envelope.Participants = append(m.envelope.Participants, one)
	}
	_, got := w.stores(m)
	w.hasLabels(got.ThreadID, map[string]string{label: "all"})
	if len(*given) == 0 || (*given)[0]["count"] != 1.0 {
		t.Errorf("it gives %v", *given)
	}
}

// Rules for a thread can ask too, as thread.onlyFrom is an address.
func TestContactsInTheRulesForAThread(t *testing.T) {
	w := newWorld(t)
	label := w.makes(1)[0]
	w.knows("@madeup.example", label)
	r := ownrules.Rule{ID: "trusted", When: ownrules.Moved, Name: "Trusted", Steps: []ownrules.Step{
		runs("thread", map[string]any{"thread": ref("trigger.thread")}),
		runs("contacts", map[string]any{"address": ref("thread.onlyFrom")}),
		{If: []any{"contacts.labels", "contains", []any{id(label)}}},
		{Do: "labelThread", Args: map[string]any{"thread": ref("trigger.thread"), "label": id(label)}},
	}}
	_, err := w.ruleChanger().Create(t.Context(), "trusted", r, ownrules.Position{At: ownrules.First})
	w.must(err)
	_, got := w.stores(said(t, 0, "ana"))
	w.hasLabels(got.ThreadID, map[string]string{label: "trusted"})
}
