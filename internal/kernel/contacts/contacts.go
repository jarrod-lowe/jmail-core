// Package contacts keeps the contacts that somebody added to an account by hand. "Contacts" in ORGANISING.md says what one is.
// Everyone who ever mailed the account is another list, which isn't here.
//
// Its errors never have a name or an address in them, so they can be logged.
package contacts

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/names"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// The limits. A list of the contacts is one reply, so all that an account can have has to fit in what AWS lets a function send.
// A test in handlers/api works that out.
const (
	Most          = 1000 // contacts in an account
	MostAddresses = 2500 // addresses of all those together
	MostOfOne     = 10   // addresses of one
	MostLabels    = 9    // on one, as on a thread
	LongestName   = 100  // characters
)

const start = "ct_" // of each ID, so that it is never META

// The names of the parts of the rows.
const (
	name      = "name"
	addresses = "addresses" // in the row beside the contacts, how many there are
	kind      = "kind"
	value     = "value"
	labels    = "labels"   // in the row of an address too, so that a rule needs no second read
	contact   = "contact"  // in the row of an address, and of a request, the ID of its contact
	count     = "contacts" // in the row beside the contacts, how many there are
)

var (
	// ErrAddress is the error for an address to look for that isn't correctly written.
	ErrAddress = errors.New("that isn't an address")
	// ErrNone is the error for a contact that isn't there.
	ErrNone = errors.New("there is no such contact")
	// ErrTooMany is the error if the account has as many contacts, or addresses of contacts, as it can.
	ErrTooMany = errors.New("the account can't have more contacts")
)

// Contact is somebody, or something, that a person added.
type Contact struct {
	ID        string
	Name      string             // or empty
	Addresses []contract.Address // as they were given, in their normal form. The value of a whole domain starts with an @
	Labels    []string           // the IDs of labels of the account's own, in their order. Deleted ones are among them
}

// Match is what a rule goes by of the contact that an address belongs to. If it belongs to none, there is nothing in it.
type Match struct {
	ID     string
	Labels []string // as those of a Contact
}

// Read gives an account's contacts, in the order of their names, or of their first address if they have none. Capital letters
// make no difference to that, and those that are still equal are in the order of their IDs.
func Read(ctx context.Context, client *dynamodb.Client, table, account string) ([]Contact, error) {
	pages := dynamodb.NewQueryPaginator(client, &dynamodb.QueryInput{
		TableName:                 &table,
		KeyConditionExpression:    aws.String(rows.PK + " = :pk"),
		ExpressionAttributeValues: rows.Item{":pk": rows.Text(rows.ContactsPartition(account))},
		ConsistentRead:            aws.Bool(true),
	})
	all := []Contact{}
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("read an account's contacts: %w", err)
		}
		for _, row := range page.Items {
			if strings.HasPrefix(text(row[rows.SK]), start) {
				all = append(all, show(row))
			}
		}
	}
	keys := make(map[string]string, len(all)) // each folded only once
	for _, c := range all {
		keys[c.ID] = names.Folded(c.title())
	}
	slices.SortFunc(all, func(a, b Contact) int {
		return cmp.Or(cmp.Compare(keys[a.ID], keys[b.ID]), cmp.Compare(a.ID, b.ID))
	})
	return all, nil
}

func (c Contact) title() string {
	if c.Name == "" && len(c.Addresses) > 0 {
		return c.Addresses[0].Value
	}
	return c.Name
}

// Find says which contact each address belongs to, in the same order, by the closest match alone: the contact with that
// address, or else with its domain, or else with the nearest domain above. The addresses are in their normal form, as a
// message has them.
func Find(ctx context.Context, client *dynamodb.Client, table, account string, all ...contract.Address) ([]Match, error) {
	found := map[string]rows.Item{}
	for some := range slices.Chunk(keysFor(account, all), rows.MaxBatch) {
		page, err := rows.ReadBatch(ctx, client, table, some, nil)
		if err != nil {
			return nil, fmt.Errorf("whose some addresses are: %w", err)
		}
		for _, row := range page {
			found[text(row[rows.PK])] = row
		}
	}
	return closest(account, all, func(key rows.Item) rows.Item { return found[text(key[rows.PK])] }), nil
}

// FindIn is Find during a change, which doesn't rely on what it gives: a contact that changes meanwhile is no reason to start
// the change again.
func FindIn(ctx context.Context, tx *commit.Tx, account string, all ...contract.Address) ([]Match, error) {
	if err := tx.Fetch(ctx, keysFor(account, all)); err != nil {
		return nil, err
	}
	return closest(account, all, tx.Fetched), nil
}

// keysFor are the keys of all the rows that can say whose these addresses are, each once.
func keysFor(account string, all []contract.Address) []rows.Item {
	var keys []rows.Item
	had := map[contract.Address]bool{}
	for _, a := range all {
		for _, m := range matches(a) {
			if !had[m] {
				had[m] = true
				keys = append(keys, addressKey(account, m))
			}
		}
	}
	return keys
}

func closest(account string, all []contract.Address, row func(key rows.Item) rows.Item) []Match {
	found := make([]Match, len(all))
	for i, a := range all {
		for _, m := range matches(a) {
			if row := row(addressKey(account, m)); row != nil {
				found[i] = Match{ID: text(row[contact]), Labels: textsIn(row[labels])}
				break
			}
		}
	}
	return found
}

// Of gives the contact that an address belongs to, as Find does, or nil if there is none. The address needn't be in its normal
// form, and can be a whole domain. It fails with ErrAddress if it isn't correctly written.
func Of(ctx context.Context, client *dynamodb.Client, table, account string, given contract.Address) (*Contact, error) {
	address, ok := Normal(given)
	if !ok {
		return nil, ErrAddress
	}
	found, err := Find(ctx, client, table, account, address)
	if err != nil || found[0].ID == "" {
		return nil, err
	}
	reply, err := client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &table, Key: rows.ContactKey(account, found[0].ID), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return nil, fmt.Errorf("read a contact: %w", err)
	}
	if len(reply.Item) == 0 { // it was deleted just then
		return nil, nil
	}
	c := show(reply.Item)
	return &c, nil
}

func addressKey(account string, a contract.Address) rows.Item {
	return rows.ContactAddressKey(account, a.Kind, a.Value)
}

func show(row rows.Item) Contact {
	c := Contact{ID: text(row[rows.SK]), Name: text(row[name]), Labels: textsIn(row[labels])}
	list, _ := row[addresses].(*types.AttributeValueMemberL)
	if list != nil {
		for _, one := range list.Value {
			if a, ok := one.(*types.AttributeValueMemberM); ok {
				c.Addresses = append(c.Addresses, contract.Address{Kind: text(a.Value[kind]), Value: text(a.Value[value])})
			}
		}
	}
	return c
}

func rowOf(account string, c Contact) rows.Item {
	row := rows.ContactKey(account, c.ID)
	if c.Name != "" {
		row[name] = rows.Text(c.Name)
	}
	list := make([]types.AttributeValue, len(c.Addresses))
	for i, a := range c.Addresses {
		list[i] = &types.AttributeValueMemberM{Value: rows.Item{kind: rows.Text(a.Kind), value: rows.Text(a.Value)}}
	}
	row[addresses], row[labels] = &types.AttributeValueMemberL{Value: list}, listOf(c.Labels...)
	return row
}

func listOf(texts ...string) types.AttributeValue {
	values := make([]types.AttributeValue, len(texts)) // never nil, as that would be sent as no value at all
	for i, one := range texts {
		values[i] = rows.Text(one)
	}
	return &types.AttributeValueMemberL{Value: values}
}

func textsIn(list types.AttributeValue) (texts []string) {
	if l, ok := list.(*types.AttributeValueMemberL); ok {
		for _, one := range l.Value {
			texts = append(texts, text(one))
		}
	}
	return texts
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}
