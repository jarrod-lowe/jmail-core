package contacts

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/names"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// What can be wrong with a part of a request, in Mistake.Why.
const (
	malformed = "malformed"
	repeated  = "repeated"
	missing   = "missing"
	tooMany   = "tooMany"
	notThere  = "notThere"
)

// Mistake says where a request is wrong, such as /addresses/2, and why.
type Mistake struct{ At, Why string }

// Refused is the error for a contact that can't be saved as it was asked for.
type Refused struct{ Mistakes []Mistake }

func (e *Refused) Error() string { return "the contact can't be saved like that" }

// Taken is the error for addresses that other contacts have.
type Taken struct{ By []TakenBy }

func (e *Taken) Error() string { return "another contact has an address" }

// TakenBy says which address of the request it is, counted from 0, and the ID of the contact that has it.
type TakenBy struct {
	Address int
	Contact string
}

// Change is what to change about a contact. What is nil stays as it is.
type Change struct {
	Name      *string            // an empty one removes it
	Addresses []contract.Address // all that it is to have
	Labels    []string           // the same. An empty list takes them all off
}

// Changer changes the contacts of one account.
type Changer struct {
	client         *dynamodb.Client
	table, account string
	user           string // the ID of the person who asks
	listeners      commit.Listeners
	now            func() time.Time
}

// New makes a Changer. The client's credentials are what limit it to the account. The listeners hear that contacts changed.
//
// Its methods fail with commit.ErrConflict if they lost to other changes every time. After any error that isn't that or one
// of this package's, the change may have been made, and the method can be called again.
func New(client *dynamodb.Client, table, account, user string, listeners commit.Listeners) *Changer {
	return &Changer{client: client, table: table, account: account, user: user, listeners: listeners, now: time.Now}
}

// Create adds a contact, whose ID it makes. The key is the client's own for the request. If this account had the same request
// with it in the last 24 hours, nothing changes, and it gives the contact that was made then as it is now, or fails with
// ErrNone if that was deleted. It fails with repeats.ErrKeyUsed if that was another request.
func (c *Changer) Create(ctx context.Context, key string, given Contact) (Contact, error) {
	wanted, places, err := clean(given)
	if err != nil {
		return Contact{}, err
	}
	request, err := repeats.Hash(struct {
		Call    string
		Contact Contact
	}{"contacts", wanted})
	if err != nil {
		return Contact{}, errors.New("a request for a contact can't be hashed") // the cause could have a part of it
	}
	return c.change(ctx, func(ctx context.Context, a *attempt) (Contact, error) {
		// The row of the request comes after those of the addresses and labels. So if an earlier one of the same request saved
		// the contact just then, and its addresses seem taken, this knows of that request.
		if err := a.fetch(ctx, wanted.Addresses, wanted.Labels); err != nil {
			return Contact{}, err
		}
		before, err := a.get(ctx, rows.RequestKey(c.account, key))
		if err != nil {
			return Contact{}, err
		}
		if repeat, err := repeats.Is(before, request, c.now()); err != nil {
			return Contact{}, err
		} else if repeat {
			return a.find(ctx, text(before[contact]))
		}
		made := wanted
		made.ID = start + strings.ToLower(rand.Text())
		if err := a.save(ctx, Contact{}, made, places); err != nil {
			return Contact{}, err
		}
		kept := repeats.Row(c.account, key, request, c.now())
		kept[contact] = rows.Text(made.ID)
		a.tx.Put(kept)
		return made, nil
	})
}

// Change changes a contact, and gives it as it then is. A label that it has already may stay though it is deleted.
func (c *Changer) Change(ctx context.Context, id string, with Change) (Contact, error) {
	return c.change(ctx, func(ctx context.Context, a *attempt) (Contact, error) {
		was, err := a.find(ctx, id)
		if err != nil {
			return Contact{}, err
		}
		wanted := was
		if with.Addresses != nil {
			wanted.Addresses = with.Addresses
		}
		if with.Labels != nil {
			wanted.Labels = with.Labels
		}
		if with.Name != nil {
			wanted.Name = *with.Name
		}
		next, places, err := clean(wanted)
		if err != nil {
			return Contact{}, err
		}
		if next.Name == was.Name && slices.Equal(next.Addresses, was.Addresses) && slices.Equal(next.Labels, was.Labels) {
			return was, nil
		}
		return next, a.save(ctx, was, next, places)
	})
}

// Delete removes a contact for good, and gives it as it was.
func (c *Changer) Delete(ctx context.Context, id string) (Contact, error) {
	return c.change(ctx, func(ctx context.Context, a *attempt) (Contact, error) {
		was, err := a.find(ctx, id)
		if err != nil {
			return Contact{}, err
		}
		for _, address := range was.Addresses {
			a.removeAddress(address)
		}
		key := rows.ContactKey(c.account, id)
		a.tx.Delete(text(key[rows.PK]), text(key[rows.SK]))
		a.finish(id, -1, -len(was.Addresses))
		return was, nil
	})
}

// clean gives a contact as it is stored, and where the request had each of its labels, as those are sorted.
func clean(given Contact) (Contact, map[string]int, error) {
	c, wrong := Contact{ID: given.ID}, []Mistake(nil)
	is := func(why, at string, n ...int) {
		for _, i := range n {
			at += "/" + strconv.Itoa(i)
		}
		wrong = append(wrong, Mistake{at, why})
	}
	if given.Name != "" {
		var ok bool
		if c.Name, ok = names.Clean(given.Name, LongestName); !ok {
			is(malformed, "/name")
		}
	}
	switch n := len(given.Addresses); {
	case n == 0:
		is(missing, "/addresses")
	case n > MostOfOne:
		is(tooMany, "/addresses")
	}
	for i, one := range given.Addresses {
		address, ok := Normal(one)
		switch {
		case !ok:
			is(malformed, "/addresses", i)
		case slices.Contains(c.Addresses, address):
			is(repeated, "/addresses", i)
		default:
			c.Addresses = append(c.Addresses, address)
		}
	}
	if len(given.Labels) > MostLabels {
		is(tooMany, "/labels")
	}
	places := map[string]int{}
	for i, id := range given.Labels {
		if _, had := places[id]; had {
			is(repeated, "/labels", i)
			continue
		}
		places[id] = i
		c.Labels = append(c.Labels, id)
	}
	if wrong != nil {
		return Contact{}, nil, &Refused{wrong}
	}
	slices.Sort(c.Labels)
	return c, places, nil
}

// attempt is one attempt at a transaction.
type attempt struct {
	*Changer
	tx   *commit.Tx
	meta rows.Item // the row beside the contacts
}

// change makes one change to the contacts, and gives the contact that it was about. Every change writes the row with how many
// there are, and reads that first. So of two at once, one starts again and sees what the other did.
func (c *Changer) change(ctx context.Context, decide func(context.Context, *attempt) (Contact, error)) (Contact, error) {
	var changed Contact
	err := commit.New(c.client, c.table, c.account, c.listeners).Do(ctx, func(ctx context.Context, tx *commit.Tx) (err error) {
		a := &attempt{Changer: c, tx: tx}
		if a.meta, err = a.get(ctx, rows.ContactsKey(c.account)); err == nil {
			changed, err = decide(ctx, a)
		}
		return err
	})
	if err != nil {
		return Contact{}, err
	}
	return changed, nil
}

func (a *attempt) get(ctx context.Context, key rows.Item) (rows.Item, error) {
	return a.tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
}

func (a *attempt) find(ctx context.Context, id string) (Contact, error) {
	if !strings.HasPrefix(id, start) { // as META would be found
		return Contact{}, ErrNone
	}
	row, err := a.get(ctx, rows.ContactKey(a.account, id))
	if err == nil && row == nil {
		err = ErrNone
	}
	return show(row), err
}

// save writes a contact, and the row of each of its addresses. was is the same contact before, or nothing if it is new. At most
// that is 32 rows, of the 100 that DynamoDB takes: 10 addresses that go and 10 that come, 9 labels to check, the contact, the
// row beside the contacts, and the log.
func (a *attempt) save(ctx context.Context, was, next Contact, places map[string]int) error {
	added := slices.DeleteFunc(slices.Clone(next.Addresses), func(one contract.Address) bool { return slices.Contains(was.Addresses, one) })
	putOn := slices.DeleteFunc(slices.Clone(next.Labels), func(id string) bool { return slices.Contains(was.Labels, id) })
	if err := a.fetch(ctx, added, putOn); err != nil {
		return err
	}
	if err := a.checkLabels(ctx, putOn, places); err != nil {
		return err
	}
	if err := a.checkFree(ctx, next, added); err != nil {
		return err
	}
	contacts, more := 0, len(next.Addresses)-len(was.Addresses)
	if was.ID == "" {
		contacts = 1
	}
	if a.has(count)+contacts > Most && contacts > 0 || a.has(addresses)+more > MostAddresses && more > 0 {
		return ErrTooMany
	}
	for _, address := range was.Addresses {
		if !slices.Contains(next.Addresses, address) {
			a.removeAddress(address)
		}
	}
	// The rows of addresses are always as their contact's row says, which this has read. So those that it had need no check.
	for _, address := range next.Addresses {
		row := addressKey(a.account, address)
		row[contact], row[labels] = rows.Text(next.ID), listOf(next.Labels...)
		if slices.Contains(added, address) {
			a.tx.Put(row)
		} else {
			a.tx.PutUnread(row)
		}
	}
	if was.ID == "" {
		a.tx.PutUnread(rowOf(a.account, next)) // its ID is random
	} else {
		a.tx.Put(rowOf(a.account, next))
	}
	a.finish(next.ID, contacts, more)
	return nil
}

// fetch reads the rows of these addresses and labels together, so that none needs a read of its own.
func (a *attempt) fetch(ctx context.Context, addresses []contract.Address, labels []string) error {
	var keys []rows.Item
	for _, address := range addresses {
		keys = append(keys, addressKey(a.account, address))
	}
	for _, id := range labels {
		keys = append(keys, rows.LabelKey(a.account, id))
	}
	return a.tx.Fetch(ctx, keys)
}

func (a *attempt) checkLabels(ctx context.Context, putOn []string, places map[string]int) error {
	var wrong []Mistake
	for _, id := range putOn {
		err := ownlabels.ErrNone
		if ownlabels.IsID(id) {
			err = ownlabels.MustBeThere(ctx, a.tx, a.account, id)
		}
		if errors.Is(err, ownlabels.ErrNone) {
			wrong = append(wrong, Mistake{fmt.Sprintf("/labels/%d", places[id]), notThere})
		} else if err != nil {
			return err
		}
	}
	if wrong != nil {
		return &Refused{wrong}
	}
	return nil
}

// checkFree fails with Taken if another contact has any of the addresses that this one is to get.
func (a *attempt) checkFree(ctx context.Context, next Contact, added []contract.Address) error {
	var by []TakenBy
	for i, address := range next.Addresses {
		if !slices.Contains(added, address) {
			continue
		}
		row, err := a.get(ctx, addressKey(a.account, address))
		if err != nil {
			return err
		}
		if row != nil {
			by = append(by, TakenBy{i, text(row[contact])})
		}
	}
	if by != nil {
		return &Taken{by}
	}
	return nil
}

func (a *attempt) removeAddress(address contract.Address) {
	key := addressKey(a.account, address)
	a.tx.DeleteUnread(text(key[rows.PK]), text(key[rows.SK]))
}

// has is a number in the row beside the contacts.
func (a *attempt) has(what string) int {
	n, _ := a.meta[what].(*types.AttributeValueMemberN)
	if n == nil {
		return 0
	}
	has, _ := strconv.Atoi(n.Value) // core wrote it
	return has
}

// finish writes the row that decides whether this goes through, with how many more contacts and addresses there are, and the
// log. That has only the contact's ID, as it goes to others.
func (a *attempt) finish(id string, contacts, more int) {
	meta := rows.ContactsKey(a.account)
	meta[count], meta[addresses] = rows.Number(int64(a.has(count)+contacts)), rows.Number(int64(a.has(addresses)+more))
	a.tx.Put(meta)
	a.tx.Log(rows.Item{
		"at": rows.Number(a.now().UnixMilli()), "who": rows.Text("user#" + a.user),
		"contacts": listOf(id), "messages": listOf(), "threads": listOf(), "events": listOf(),
	})
}
