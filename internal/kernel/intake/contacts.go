package intake

import (
	"cmp"
	"context"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/contacts"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
)

// OfContacts takes an address, which is one text or a list of them, and gives what the contacts that those belong to have
// between them:
//   - labels: a list of the IDs of the labels that any of them has, each once. It is empty if no contact was found.
//   - count: how many contacts were found.
//   - id: the ID of the contact, if exactly one was found.
//
// The commit doesn't rely on any of it. So if a contact changes at the same moment, the change is as if it had come just before that.
func (p *placing) OfContacts(ctx context.Context, args rules.Values) (rules.Values, error) {
	var given []any
	switch address := args["address"].(type) {
	case string:
		given = []any{address}
	case []any:
		given = address
	default: // a value that came with a timer can be anything
		return nil, nil
	}
	var all []contract.Address
	for _, one := range given {
		if value, ok := one.(string); ok {
			// A rule has only the text of an address, and not its kind. So whoever adds a second kind has to decide here which of
			// them a text is.
			address := contract.Address{Kind: contacts.Email, Value: value}
			// A person may have written it in the rule. One from a message stays as it is.
			normal, _ := contacts.Normal(address)
			all = append(all, cmp.Or(normal, address))
		}
	}
	matches, err := contacts.FindIn(ctx, p.tx, p.account, all...)
	if err != nil {
		return nil, err
	}
	found, had, on := map[string]bool{}, map[string]bool{}, []any{}
	values := rules.Values{}
	for _, m := range matches {
		if m.ID == "" || found[m.ID] {
			continue
		}
		found[m.ID] = true
		values["id"] = m.ID
		for _, label := range m.Labels {
			if !had[label] {
				had[label] = true
				on = append(on, rules.ID(label))
			}
		}
	}
	if len(found) != 1 {
		delete(values, "id")
	}
	values["labels"], values["count"] = on, float64(len(found))
	return values, nil
}
