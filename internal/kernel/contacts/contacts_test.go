package contacts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit/committest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const account = "a1"

var noContact = start + strings.Repeat("a", 26)

// world is an account, and what the clients that are open hear of it.
type world struct {
	*testing.T
	server *dynamotest.Server
	client *dynamodb.Client
	heard  *committest.Heard
}

func newWorld(t *testing.T, faults dynamotest.Faults) *world {
	t.Helper()
	table := dynamotest.NewTable(t, faults)
	server := dynamotest.New(t, table.Answer)
	return &world{t, server, dynamodb.NewFromConfig(server.Config()), &committest.Heard{}}
}

func (w *world) changer() *Changer { return New(w.client, "main", account, "u1", w.heard) }

func emails(values ...string) []contract.Address {
	all := []contract.Address{}
	for _, v := range values {
		all = append(all, contract.Address{Kind: Email, Value: v})
	}
	return all
}

func (w *world) create(key string, c Contact) Contact {
	w.Helper()
	made, err := w.changer().Create(w.Context(), key, c)
	if err != nil {
		w.Fatalf("add a contact: %v", err)
	}
	return made
}

func (w *world) label(name string) string {
	w.Helper()
	label, err := ownlabels.New(w.client, "main", account, "u1", commit.Nobody).Create(w.Context(), "label "+name, name)
	if err != nil {
		w.Fatal(err)
	}
	return label.ID
}

func (w *world) deleteLabel(id string) {
	w.Helper()
	if err := ownlabels.New(w.client, "main", account, "u1", commit.Nobody).Delete(w.Context(), id); err != nil {
		w.Fatal(err)
	}
}

func (w *world) all() []Contact {
	w.Helper()
	found, err := Read(w.Context(), w.client, "main", account)
	if err != nil {
		w.Fatal(err)
	}
	return found
}

// has fails the test unless these are the contacts, in this order.
func (w *world) has(when string, want ...Contact) {
	w.Helper()
	if got := w.all(); !slices.EqualFunc(got, want, same) {
		w.Errorf("%s: the contacts are %+v, not %+v", when, got, want)
	}
}

func same(a, b Contact) bool {
	return a.ID == b.ID && a.Name == b.Name && slices.Equal(a.Addresses, b.Addresses) && slices.Equal(a.Labels, b.Labels)
}

// belongs fails the test unless an address belongs to this contact, with its labels. Find and FindIn have to agree.
func (w *world) belongs(address string, to Contact) {
	w.Helper()
	found, err := Find(w.Context(), w.client, "main", account, emails(address)...)
	if err != nil || len(found) != 1 || found[0].ID != to.ID || !slices.Equal(found[0].Labels, to.Labels) {
		w.Errorf("%s belongs to %+v, with the error %v, and not to %s", address, found, err, to.ID)
	}
	var in []Match
	if err := commit.New(w.client, "main", account, commit.Nobody).Do(w.Context(), func(ctx context.Context, tx *commit.Tx) (err error) {
		in, err = FindIn(ctx, tx, account, emails(address)...)
		return err
	}); err != nil || !reflect.DeepEqual(in, found) {
		w.Errorf("during a change, %s belongs to %+v, with the error %v", address, in, err)
	}
}

// rows are all those in the table whose partition key has this after the account.
func (w *world) rows(part string) []rows.Item {
	w.Helper()
	reply, err := w.client.Scan(w.Context(), &dynamodb.ScanInput{TableName: new("main")})
	if err != nil {
		w.Fatal(err)
	}
	return slices.DeleteFunc(reply.Items, func(row rows.Item) bool { return !strings.HasPrefix(text(row[rows.PK]), "A#"+account+"#"+part) })
}

// isSound fails the test unless the rows of addresses and the counts are as the contacts say.
func (w *world) isSound(when string) {
	w.Helper()
	all, want := w.all(), map[string]string{}
	for _, c := range all {
		for _, a := range c.Addresses {
			if key := text(addressKey(account, a)[rows.PK]); want[key] == "" {
				want[key] = c.ID + fmt.Sprint(c.Labels)
			} else {
				w.Errorf("%s: two contacts have one address", when)
			}
		}
	}
	got := map[string]string{}
	for _, row := range w.rows("CA#") {
		got[text(row[rows.PK])] = text(row[contact]) + fmt.Sprint(textsIn(row[labels]))
	}
	if !reflect.DeepEqual(got, want) {
		w.Errorf("%s: the rows of addresses are %v, not %v", when, got, want)
	}
	for _, row := range w.rows("CONTACTS") {
		if text(row[rows.SK]) == "META" {
			if a := (&attempt{meta: row}); a.has(count) != len(all) || a.has(addresses) != len(want) {
				w.Errorf("%s: it counts %d contacts and %d addresses, not %d and %d", when, a.has(count), a.has(addresses), len(all), len(want))
			}
		}
	}
}

func fails(t *testing.T, what string, want error) func(Contact, error) {
	return func(_ Contact, err error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Errorf("%s: the error is %v, not %v", what, err, want)
		}
	}
}

// refuses fails the test unless these are the mistakes, each as its place and why.
func refuses(t *testing.T, what string, want ...string) func(Contact, error) {
	return func(_ Contact, err error) {
		t.Helper()
		var got []string
		if refused, ok := errors.AsType[*Refused](err); ok {
			for _, m := range refused.Mistakes {
				got = append(got, m.At+" "+m.Why)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: the mistakes are %q, not %q, with the error %v", what, got, want, err)
		}
	}
}

// isTaken fails the test unless other contacts have these addresses.
func isTaken(t *testing.T, what string, want ...TakenBy) func(Contact, error) {
	return func(_ Contact, err error) {
		t.Helper()
		if taken, ok := errors.AsType[*Taken](err); !ok || !slices.Equal(taken.By, want) {
			t.Errorf("%s: the error is %v, not that %+v", what, err, want)
		}
	}
}

func TestAContactsLife(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.has("at first")
	w.belongs("a@shop.example", Contact{})
	orders, family := w.label("Orders"), w.label("Family")
	shop := w.create("k1", Contact{Name: " A \n shop ", Addresses: emails("@Shop.example", "Me@other.example"), Labels: []string{orders}})
	if !regexp.MustCompile(`^ct_[a-z2-7]{26}$`).MatchString(shop.ID) ||
		!same(shop, Contact{shop.ID, "A shop", emails("@shop.example", "me@other.example"), []string{orders}}) {
		t.Errorf("the contact is %+v", shop)
	}
	w.heard.Expect(t, "made", "a1/")
	sam := w.create("k2", Contact{Addresses: emails("sam@home.example")})
	w.heard.Expect(t, "another made", "a1/")
	w.has("two", shop, sam)
	w.isSound("two")
	w.belongs("me@other.example", shop)
	w.belongs("you@other.example", Contact{})

	change := func(what string, with Change, want Contact) {
		t.Helper()
		for range 2 { // the second changes nothing, so nobody hears of it
			if got, err := w.changer().Change(t.Context(), shop.ID, with); err != nil || !same(got, want) {
				t.Errorf("%s: it is %+v, with the error %v", what, got, err)
			}
		}
		w.heard.Expect(t, what, "a1/")
		w.isSound(what)
		w.has(what, want, sam)
	}
	shop.Name = "B"
	change("another name", Change{Name: new(" B ")}, shop)
	shop.Labels = []string{orders, family}
	slices.Sort(shop.Labels)
	change("another label", Change{Labels: []string{family, orders}}, shop)
	w.belongs("a@shop.example", shop)
	shop.Addresses = emails("me@other.example", "@new.example")
	change("other addresses", Change{Addresses: emails("me@other.example", "@NEW.example")}, shop)
	w.belongs("a@shop.example", Contact{})
	w.belongs("a@new.example", shop)
	shop.Name = ""
	change("no name", Change{Name: new("")}, shop)
	shop.Labels = nil
	change("no labels", Change{Labels: []string{}}, shop)

	if got, err := w.changer().Delete(t.Context(), shop.ID); err != nil || !same(got, shop) {
		t.Errorf("deleted, it was %+v, with the error %v", got, err)
	}
	w.heard.Expect(t, "deleted", "a1/")
	w.has("deleted", sam)
	w.isSound("deleted")
	w.belongs("a@new.example", Contact{})
	fails(t, "deleted again", ErrNone)(w.changer().Delete(t.Context(), shop.ID))
	if n := len(w.rows("LOG")); n != 10 { // two are of the labels
		t.Errorf("there are %d rows in the log, not one for each change", n)
	}
	w.create("k3", Contact{Addresses: emails("@new.example")}) // it is free again
}

func TestAContactThatIsNotThere(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.create("k1", Contact{Addresses: emails("a@shop.example")})
	for _, id := range []string{noContact, "META"} {
		fails(t, "change", ErrNone)(w.changer().Change(t.Context(), id, Change{Name: new("x")}))
		fails(t, "delete", ErrNone)(w.changer().Delete(t.Context(), id))
	}
}

func TestTheClosestMatchWinsAlone(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	one, two := w.label("One"), w.label("Two")
	shop := w.create("k1", Contact{Addresses: emails("@shop.example"), Labels: []string{one}})
	mail := w.create("k2", Contact{Addresses: emails("@mail.shop.example"), Labels: []string{two}})
	sam := w.create("k3", Contact{Addresses: emails("sam@mail.shop.example")})
	top := w.create("k4", Contact{Addresses: emails("@example")})
	for address, to := range map[string]Contact{
		"sam@mail.shop.example": sam, "a@mail.shop.example": mail, "a@x.mail.shop.example": mail, "a@shop.example": shop,
		"a@other.shop.example": shop, "a@evil-shop.example": top, "a@shop.example.test": {}, "@mail.shop.example": mail, "@b.shop.example": shop,
	} {
		w.belongs(address, to)
	}
	if got, err := Of(t.Context(), w.client, "main", account, emails("A@Mail.SHOP.example")[0]); err != nil || got == nil || !same(*got, mail) {
		t.Errorf("the contact is %+v, with the error %v", got, err)
	}
	if got, err := Of(t.Context(), w.client, "main", account, emails("a@nobody.test")[0]); err != nil || got != nil {
		t.Errorf("nobody's address has %+v, with the error %v", got, err)
	}
	if _, err := Of(t.Context(), w.client, "main", account, emails("a")[0]); !errors.Is(err, ErrAddress) {
		t.Errorf("what is no address gives the error %v", err)
	}
}

// Many addresses take one read, and the same row is asked for once.
func TestFindManyAtOnce(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	shop := w.create("k1", Contact{Addresses: emails("@shop.example")})
	all := append(emails("a@shop.example", "b@shop.example", "a@shop.example", "x"), contract.Address{Kind: "madeup", Value: "a@shop.example"})
	before := len(w.server.Requests())
	found, err := Find(t.Context(), w.client, "main", account, all...)
	if err != nil || len(found) != 5 || found[0].ID != shop.ID || found[1].ID != shop.ID || found[2].ID != shop.ID || found[3].ID != "" || found[4].ID != "" {
		t.Errorf("they belong to %+v, with the error %v", found, err)
	}
	if n := len(w.server.Requests()) - before; n != 1 {
		t.Errorf("it took %d reads", n)
	}
	if found, err := Find(t.Context(), w.client, "main", account); err != nil || len(found) != 0 {
		t.Errorf("no addresses belong to %+v, with the error %v", found, err)
	}
	var many []contract.Address
	for i := range 150 {
		many = append(many, emails(fmt.Sprintf("a@m%d.shop.example", i))...)
	}
	if found, err = Find(t.Context(), w.client, "main", account, many...); err != nil || slices.ContainsFunc(found, func(m Match) bool { return m.ID != shop.ID }) {
		t.Errorf("more than fit in one read gives the error %v, or another contact", err)
	}
}

func TestAnAddressBelongsToOneContact(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	shop := w.create("k1", Contact{Addresses: emails("@shop.example", "a@b.example")})
	sam := w.create("k2", Contact{Addresses: emails("sam@shop.example")}) // which is closer, and not the same
	isTaken(t, "make one", TakenBy{1, shop.ID}, TakenBy{2, sam.ID})(
		w.changer().Create(t.Context(), "k3", Contact{Addresses: emails("new@b.example", "@SHOP.example", "sam@shop.example")}))
	isTaken(t, "change one", TakenBy{1, shop.ID})(
		w.changer().Change(t.Context(), sam.ID, Change{Addresses: emails("sam@shop.example", "a@b.example")}))
	w.has("after both", shop, sam)
	w.isSound("after both")
}

func TestWhatIsWrong(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	label, gone := w.label("Orders"), w.label("Gone")
	w.deleteLabel(gone)
	sam := w.create("k1", Contact{Addresses: emails("sam@home.example")})
	many := make([]string, 11)
	for i := range many {
		many[i] = fmt.Sprintf("a%d@shop.example", i)
	}
	for name, tc := range map[string]struct {
		given Contact
		want  []string
	}{
		"no address":       {Contact{Name: "A"}, []string{"/addresses missing"}},
		"too many":         {Contact{Addresses: emails(many...)}, []string{"/addresses tooMany"}},
		"all at once":      {Contact{Name: " ", Addresses: emails("a", "a@b.example", "A@B.example")}, []string{"/name malformed", "/addresses/0 malformed", "/addresses/2 repeated"}},
		"another kind":     {Contact{Addresses: []contract.Address{{Kind: "madeup", Value: "a@b.example"}}}, []string{"/addresses/0 malformed"}},
		"a label twice":    {Contact{Addresses: emails("a@b.example"), Labels: []string{label, label}}, []string{"/labels/1 repeated"}},
		"too many labels":  {Contact{Addresses: emails("a@b.example"), Labels: strings.Fields("lb_a lb_b lb_c lb_d lb_e lb_f lb_g lb_h lb_i lb_j")}, []string{"/labels tooMany"}},
		"labels not there": {Contact{Addresses: emails("a@b.example"), Labels: []string{"lb_z", label, gone, "flagged", "META"}}, []string{"/labels/3 notThere", "/labels/4 notThere", "/labels/0 notThere", "/labels/2 notThere"}},
	} {
		_, err := w.changer().Create(t.Context(), "k2", tc.given)
		_, changed := w.changer().Change(t.Context(), sam.ID, Change{Addresses: append(emails(), tc.given.Addresses...), Labels: tc.given.Labels, Name: nameOf(tc.given)})
		for what, err := range map[string]error{"make: ": err, "change: ": changed} {
			refused, ok := errors.AsType[*Refused](err)
			var got []string
			if ok {
				for _, m := range refused.Mistakes {
					got = append(got, m.At+" "+m.Why)
				}
			}
			slices.Sort(got)
			slices.Sort(tc.want)
			if !slices.Equal(got, tc.want) {
				t.Errorf("%s%s: the mistakes are %q, not %q, with the error %v", what, name, got, tc.want, err)
			}
		}
	}
	w.has("after all that", sam)
	refuses(t, "too long a name", "/name malformed")(w.changer().Change(t.Context(), sam.ID, Change{Name: new(strings.Repeat("é", LongestName+1))}))
	if got, err := w.changer().Change(t.Context(), sam.ID, Change{Name: new(strings.Repeat("é", LongestName))}); err != nil || got.Name == "" {
		t.Errorf("the longest name gives the error %v", err)
	}
}

func nameOf(c Contact) *string {
	if c.Name == "" {
		return nil
	}
	return &c.Name
}

// As on a thread, a deleted label stays, and comes back when it is restored. It can be taken off, but not put on.
func TestADeletedLabelStaysOnAContact(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	label, other := w.label("Orders"), w.label("Other")
	shop := w.create("k1", Contact{Addresses: emails("@shop.example"), Labels: []string{label}})
	w.deleteLabel(label)
	w.has("the label was deleted", shop)
	w.belongs("a@shop.example", shop)
	shop.Labels = []string{label, other}
	slices.Sort(shop.Labels)
	if got, err := w.changer().Change(t.Context(), shop.ID, Change{Name: new(""), Labels: []string{label, other}}); err != nil || !same(got, shop) {
		t.Errorf("with another label too, it is %+v, with the error %v", got, err)
	}
	if got, err := w.changer().Change(t.Context(), shop.ID, Change{Labels: []string{other}}); err != nil || len(got.Labels) != 1 {
		t.Errorf("without it, it is %+v, with the error %v", got, err)
	}
	refuses(t, "put it on again", "/labels/0 notThere")(w.changer().Change(t.Context(), shop.ID, Change{Labels: []string{label}}))
	w.isSound("after that")
}

func TestTheOrder(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	for i, c := range []Contact{{Name: "b"}, {Name: "C"}, {Addresses: emails("bb@x.example")}, {Name: "A"}, {Name: "É"}} {
		if c.Addresses == nil {
			c.Addresses = emails(fmt.Sprintf("z%d@x.example", i))
		}
		w.create(fmt.Sprint(i), c)
	}
	var got []string
	for _, c := range w.all() {
		got = append(got, c.title())
	}
	if want := []string{"A", "b", "bb@x.example", "C", "É"}; !slices.Equal(got, want) {
		t.Errorf("the order is %q, not %q", got, want)
	}
}

func TestARepeatMakesNoSecond(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	label := w.label("Orders")
	shop := Contact{Name: "Shop", Addresses: emails("@shop.example"), Labels: []string{label}}
	first := w.create("k1", shop)
	w.heard.Expect(t, "made", "a1/")
	w.deleteLabel(label) // a repeat puts nothing on
	if again := w.create("k1", shop); !same(again, first) {
		t.Errorf("a repeat gives %+v", again)
	}
	w.heard.Expect(t, "a repeat")
	fails(t, "the key with another request", repeats.ErrKeyUsed)(w.changer().Create(t.Context(), "k1", Contact{Addresses: emails("@shop.example")}))
	if _, err := w.changer().Change(t.Context(), first.ID, Change{Name: new("B"), Addresses: emails("@b.example")}); err != nil {
		t.Fatal(err)
	}
	if again := w.create("k1", shop); again.ID != first.ID || again.Name != "B" {
		t.Errorf("after a change, a repeat gives %+v", again)
	}
	if _, err := w.changer().Delete(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	fails(t, "a repeat after it was deleted", ErrNone)(w.changer().Create(t.Context(), "k1", shop))
	c := w.changer()
	c.now = func() time.Time { return time.Now().Add(repeats.Kept + time.Second) }
	shop.Labels = nil
	if later, err := c.Create(t.Context(), "k1", shop); err != nil || later.ID == first.ID {
		t.Errorf("a day later the key gives %+v, with the error %v", later, err)
	}
}

func TestTheMostContacts(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	sam := w.create("k1", Contact{Addresses: emails("a@sam.example", "b@sam.example")})
	counted := func(contacts, all int64) { // as making them would take long
		t.Helper()
		row := rows.ContactsKey(account)
		row[rows.Rev], row[count], row[addresses] = rows.Text("r"), rows.Number(contacts), rows.Number(all)
		if err := rows.PutAll(t.Context(), w.client, "main", []rows.Item{row}); err != nil {
			t.Fatal(err)
		}
	}
	more := Contact{Addresses: emails("a@more.example", "b@more.example")}
	counted(Most, Most)
	fails(t, "one more contact", ErrTooMany)(w.changer().Create(t.Context(), "k2", more))
	if _, err := w.changer().Change(t.Context(), sam.ID, Change{Addresses: emails("a@sam.example", "c@sam.example", "d@sam.example")}); err != nil {
		t.Errorf("a full account can't give a contact another address: %v", err)
	}
	counted(5, MostAddresses-1)
	fails(t, "two more addresses", ErrTooMany)(w.changer().Create(t.Context(), "k2", more))
	counted(5, MostAddresses)
	for _, values := range [][]string{{"x@sam.example", "y@sam.example", "z@sam.example"}, {"x@sam.example"}} { // as many, and fewer
		if _, err := w.changer().Change(t.Context(), sam.ID, Change{Addresses: emails(values...)}); err != nil {
			t.Errorf("an account with all its addresses can't change them: %v", err)
		}
	}
	counted(Most-1, MostAddresses-2)
	w.create("k2", more)
	fails(t, "one more", ErrTooMany)(w.changer().Create(t.Context(), "k3", Contact{Addresses: emails("c@more.example")}))
}

// The biggest change has to fit in a transaction, which a stand-in for DynamoDB checks too.
func TestTheBiggestChange(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	var ids, before, after []string
	for i := range MostLabels {
		ids = append(ids, w.label(fmt.Sprint("label ", i)))
	}
	for i := range MostOfOne {
		before, after = append(before, fmt.Sprintf("@a%d.example", i)), append(after, fmt.Sprintf("@b%d.example", i))
	}
	c := w.create("k1", Contact{Addresses: emails(before...)})
	if _, err := w.changer().Change(t.Context(), c.ID, Change{Addresses: emails(after...), Labels: ids}); err != nil {
		t.Fatal(err)
	}
	w.isSound("after it")
	requests := w.server.Requests()
	last := requests[len(requests)-1]
	for i := len(requests) - 1; last.Operation != "TransactWriteItems"; i-- {
		last = requests[i]
	}
	if items, _ := last.Body["TransactItems"].([]any); len(items) != 32 {
		t.Errorf("it has %d rows, not the 32 that save says", len(items))
	}
}

// Nothing goes wrong whatever happens at once, and whatever DynamoDB does. Each worker makes, changes and deletes contacts with
// the same few addresses, and a client's repeats come at once.
func TestChangesAtOnce(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{Conflict: 0.05})
	label := w.label("Orders")
	some := []string{"@shop.example", "a@shop.example", "@mail.shop.example", "b@shop.example"}
	var group sync.WaitGroup
	for n := range 8 {
		group.Go(func() {
			for i := range 12 {
				made, err := w.changer().Create(t.Context(), fmt.Sprint(n/2, "-", i), Contact{Addresses: emails(some[(n/2+i)%4])})
				switch {
				case err == nil && i%3 == 0:
					_, err = w.changer().Change(t.Context(), made.ID, Change{Addresses: emails(some[(n+i+1)%4], some[(n+i+2)%4]), Labels: []string{label}})
				case err == nil:
					_, err = w.changer().Delete(t.Context(), made.ID)
				}
				if _, taken := errors.AsType[*Taken](err); err != nil && !taken && !errors.Is(err, ErrNone) && !errors.Is(err, commit.ErrConflict) {
					t.Errorf("the error is %v", err)
				}
			}
		})
	}
	group.Wait()
	w.isSound("after all")
}

// Two contacts ask for one address at the same moment, and only one gets it. The other goes through just after this one saw
// that the address was free.
func TestAnAddressThatIsTakenJustThen(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	other := &world{T: t, client: dynamodb.NewFromConfig(table.Config()), heard: &committest.Heard{}}
	var first Contact
	between := dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		status, body := table.Answer(r)
		if r.Operation == "BatchGetItem" && first.ID == "" {
			first = other.create("k1", Contact{Addresses: emails("@shop.example")})
		}
		return status, body
	})
	w := &world{T: t, client: dynamodb.NewFromConfig(between.Config()), heard: other.heard}
	_, err := w.changer().Create(t.Context(), "k2", Contact{Addresses: emails("@shop.example")})
	isTaken(t, "an address that was free until just then", TakenBy{0, first.ID})(Contact{}, err)
	w.has("after both", first)
}

// The same request several times at once adds one contact, and each gets it. None is told that the address is taken.
func TestRepeatsAtOnce(t *testing.T) {
	for range 20 {
		w := newWorld(t, dynamotest.Faults{})
		got, errs := make([]Contact, 5), make([]error, 5)
		var group sync.WaitGroup
		for i := range got {
			group.Go(func() {
				got[i], errs[i] = w.changer().Create(t.Context(), "k1", Contact{Addresses: emails("@shop.example")})
			})
		}
		group.Wait()
		for i := range got {
			if errs[i] != nil || !same(got[i], got[0]) {
				t.Fatalf("one gets %+v and the error %v, and another %+v", got[i], errs[i], got[0])
			}
		}
		w.has("after repeats at once", got[0])
	}
}

// The log goes to others, and the row of a request and the errors can be shown, so none of them has a name or an address.
func TestNamesAndAddressesAreOnlyInTheirOwnRows(t *testing.T) {
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	w := newWorld(t, dynamotest.Faults{})
	made := w.create("k1", Contact{Name: "secret", Addresses: emails("@secret.example")})
	_, taken := w.changer().Create(t.Context(), "k2", Contact{Addresses: emails("@secret.example")})
	_, used := w.changer().Create(t.Context(), "k1", Contact{Name: "secret too", Addresses: emails("@secret.example")})
	_, wrong := w.changer().Create(t.Context(), "k3", Contact{Name: "secret\x00", Addresses: emails("secret", "secret@\x00")})
	_, none := Of(t.Context(), w.client, "main", account, emails("secret")[0])
	if taken == nil || used == nil || wrong == nil || none == nil {
		t.Error("something that is wrong has no error")
	}
	if said := log.String() + fmt.Sprintf("%v %+v %v %+v %v", taken, taken, used, wrong, none); strings.Contains(said, "secret") {
		t.Errorf("the log and the errors say %q", said)
	}
	for _, part := range []string{"LOG", "IDEM"} {
		found := w.rows(part)
		if len(found) != 1 {
			t.Fatalf("there are %d rows in %s", len(found), part)
		}
		for name, value := range found[0] {
			if v, ok := value.(*types.AttributeValueMemberS); ok && strings.Contains(v.Value, "secret") {
				t.Errorf("%s has it in %s", part, name)
			}
		}
	}
	if row := w.rows("LOG")[0]; !slices.Equal(textsIn(row["contacts"]), []string{made.ID}) || text(row["who"]) != "user#u1" {
		t.Error("the log doesn't say which contact changed, or who did it")
	}
}
