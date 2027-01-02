package ownrules

import (
	"context"
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const most = 200 // rules in an account, in all its lists

var (
	// ErrNone is the error for a rule that isn't there.
	ErrNone = errors.New("there is no such rule")
	// ErrTaken is the error for an ID that another rule has.
	ErrTaken = errors.New("another rule has that ID")
	// ErrTooMany is the error if the account has as many rules as it can.
	ErrTooMany = errors.New("the account can't have more rules")
)

// Position is where a rule goes in the list of its trigger. It has exactly one of these.
type Position struct {
	Before, After string // the ID of another rule in that list
	At            string // First or Last
}

// What Position.At can be.
const (
	First = "first"
	Last  = "last"
)

// Change is what to change about a rule. What is nil stays as it is.
type Change struct {
	Name, Description *string
	Enabled           *bool
	From              *From // the version of a starting rule that it was made from or compared with, which is the one there is now
	Steps             []Step
	Position          *Position
}

// Changer changes the rules of one account.
type Changer struct {
	// Types are what the types of message registered with, as a rule can use their variables. Create and Change need them.
	Types []contract.Manifest

	client         *dynamodb.Client
	table, account string
	user           string // the ID of the person who asks
	listeners      commit.Listeners
	now            func() time.Time
}

// NewChanger makes a Changer. The client's credentials are what limit it to the account.
//
// If the account has no copy of the starting rules yet, the first change makes it too, as Running does. The methods fail with
// commit.ErrConflict if they lost to other changes every time, and with a *Refused if the rule would have mistakes. After any
// error that isn't one of those or of this package's others, the change may have been made.
func NewChanger(client *dynamodb.Client, table, account, user string, listeners commit.Listeners) *Changer {
	return &Changer{client: client, table: table, account: account, user: user, listeners: listeners, now: time.Now}
}

// Create adds a rule. The key is the client's own for the request. If this account had the same request with it in the last 24
// hours, nothing changes, and it gives the rule as it is now, or fails with ErrNone if that was deleted since. It fails with
// repeats.ErrKeyUsed if that was another request. If the rule has a From, that is as in Change.
//
// If a rule with a From names a starting label that the account has never had, saving it makes that label. It fails with
// ownlabels.ErrTooMany if there is no room for it.
func (c *Changer) Create(ctx context.Context, key string, r Rule, to Position) (Rule, error) {
	request, err := repeats.Hash(struct {
		Call string
		Rule Rule
		To   Position
	}{"rules", r, to})
	if err != nil {
		return Rule{}, errors.New("a request for a rule can't be hashed") // the cause could have a part of it
	}
	return c.change(ctx, func(ctx context.Context, a *attempt) (Rule, error) {
		before, err := a.get(ctx, rows.RequestKey(c.account, key))
		if err != nil {
			return Rule{}, err
		}
		if repeat, err := repeats.Is(before, request, c.now()); err != nil {
			return Rule{}, err
		} else if repeat {
			return a.find(r.ID)
		}
		found := mistakes(r, c.Types...)
		if r.From != nil {
			found = append(found, sourceMistakes(r)...)
			if r, err = compared(r); err != nil {
				return Rule{}, err
			}
		}
		if !a.move(r, to) {
			found = append(found, notBeside(to))
		}
		switch {
		case len(found) > 0:
			return Rule{}, &Refused{found}
		case a.count > most:
			return Rule{}, ErrTooMany
		case a.had(r.ID):
			return Rule{}, ErrTaken
		}
		if _, err := a.needs(ctx, r); err != nil {
			return Rule{}, err
		}
		a.tx.Put(repeats.Row(c.account, key, request, c.now()))
		return r, a.save(r)
	})
}

// Change changes a rule. If its steps are given, or if it is turned on, all of it is checked, as a release can check more
// than the one that saved it. A new From or new steps can bring a label, as in Create.
func (c *Changer) Change(ctx context.Context, id string, with Change) (Rule, error) {
	return c.change(ctx, func(ctx context.Context, a *attempt) (Rule, error) {
		r, err := a.find(id)
		if err != nil {
			return Rule{}, err
		}
		was, wasIn, wasOn := text(a.written[id]), slices.Clone(a.order[r.When]), r.IsOn()
		if with.Name != nil {
			r.Name = *with.Name
		}
		if with.Description != nil {
			r.Description = *with.Description
		}
		if with.Enabled != nil && *with.Enabled != wasOn {
			r.Enabled = with.Enabled
		}
		same := true
		if with.Steps != nil {
			if same, err = areSame(r.Steps, with.Steps); err != nil {
				return Rule{}, err
			}
			r.Steps = with.Steps
		}
		if with.From != nil {
			r.From = with.From
		}
		if r.From != nil && (with.From != nil || !same) {
			if r, err = compared(r); err != nil {
				return Rule{}, err
			}
		}
		found := mistakes(r, c.Types...)
		if with.Steps == nil && (wasOn || !r.IsOn()) {
			// Whatever is wrong with its steps, it can be moved, called something else and turned off.
			found = slices.DeleteFunc(found, func(m Mistake) bool { return m.At != "" && m.At != "/name" })
		}
		if with.From != nil {
			found = append(found, sourceMistakes(r)...)
		}
		if with.Position != nil && !a.move(r, *with.Position) {
			found = append(found, notBeside(*with.Position))
		}
		if len(found) > 0 {
			return Rule{}, &Refused{found}
		}
		makes := false
		if with.From != nil || with.Steps != nil {
			if makes, err = a.needs(ctx, r); err != nil {
				return Rule{}, err
			}
		}
		row, err := rowOf(c.account, r)
		if err != nil || !makes && text(row[rule]) == was && slices.Equal(a.order[r.When], wasIn) {
			return r, err
		}
		return r, a.save(r)
	})
}

// Delete removes a rule, and gives it as it was.
func (c *Changer) Delete(ctx context.Context, id string) (Rule, error) {
	return c.change(ctx, func(_ context.Context, a *attempt) (Rule, error) {
		r, err := a.find(id)
		if err != nil {
			return Rule{}, err
		}
		a.order[r.When] = without(a.order[r.When], id)
		a.saveOrder(id)
		key := rows.RuleKey(c.account, id)
		a.tx.DeleteUnread(text(key[rows.PK]), text(key[rows.SK]))
		return r, nil
	})
}

func areSame(a, b []Step) (bool, error) {
	first, err1 := json.Marshal(a, json.Deterministic(true))
	second, err2 := json.Marshal(b, json.Deterministic(true))
	if err1 != nil || err2 != nil {
		return false, errors.New("the steps of a rule can't be compared") // the cause could have a part of them
	}
	return string(first) == string(second), nil
}

// attempt is one attempt at a transaction, with the rules that it goes by.
type attempt struct {
	*Changer
	tx      *commit.Tx
	copies  []rows.Item                     // the first copy, if the account has none yet
	meta    rows.Item                       // the row that every change writes
	order   map[string][]string             // the IDs of the rules of each trigger, also of one that can't be read
	rules   []Rule                          // those that can be read
	written map[string]types.AttributeValue // each rule as it is stored, by its ID
	count   int                             // of the rules in order
	labels  ownlabels.Missing               // those that come with the copies, and with the rule that is saved
}

// change makes one change to the rules, and gives the rule that it was about. A commit can't check a query, so every change
// writes the row with the order, and reads that first, as ownlabels does.
func (c *Changer) change(ctx context.Context, decide func(context.Context, *attempt) (Rule, error)) (Rule, error) {
	var changed Rule
	err := commit.New(c.client, c.table, c.account, c.listeners).Do(ctx, func(ctx context.Context, tx *commit.Tx) error {
		a := &attempt{Changer: c, tx: tx, order: map[string][]string{}, written: map[string]types.AttributeValue{}}
		if err := a.read(ctx); err != nil {
			return err
		}
		r, err := decide(ctx, a)
		if err != nil {
			return err
		}
		shown := []Rule{r}
		// This is before the change is saved, so that if it fails, nothing is lost of a rule that is deleted.
		if err := withProblems(ctx, c.client, c.table, c.account, shown, a.labels); err != nil {
			return err
		}
		changed = shown[0]
		return nil
	})
	if err != nil {
		return Rule{}, err
	}
	return changed, nil
}

func (a *attempt) read(ctx context.Context) error {
	var err error
	if a.meta, err = a.get(ctx, rows.RulesKey(a.account)); err != nil {
		return err
	}
	var stored []rows.Item
	if a.meta == nil {
		if stored, err = Items(a.account, starting()); err != nil {
			return err
		}
		a.copies, a.meta = stored[1:], stored[0]
		if err := a.withLabels(ctx, starting()...); err != nil {
			return err
		}
	} else if stored, err = read(ctx, a.client, a.table, a.account); err != nil {
		return err
	}
	for _, row := range stored {
		a.written[text(row[rows.SK])] = row[rule]
	}
	lists, ok := a.meta[order].(*types.AttributeValueMemberM)
	if !ok {
		return errors.New("the order of an account's rules can't be read") // a change would lose them all
	}
	for when, value := range lists.Value {
		list, ok := value.(*types.AttributeValueMemberL)
		if !ok {
			return errors.New("the order of some of an account's rules can't be read")
		}
		for _, id := range list.Value {
			a.order[when] = append(a.order[when], text(id))
		}
		a.count += len(list.Value)
		a.rules = append(a.rules, inOrder(ctx, a.meta, stored, when)...)
	}
	return nil
}

// withLabels notes which starting labels come with these rules.
func (a *attempt) withLabels(ctx context.Context, all ...Rule) (err error) {
	a.labels, err = ownlabels.MissingIn(ctx, a.tx, a.client, a.table, a.account, labelsIn(all...)...)
	return err
}

// needs says whether saving a rule makes a starting label that it names.
func (a *attempt) needs(ctx context.Context, r Rule) (bool, error) {
	if r.From == nil {
		return false, nil
	}
	all := []Rule{r}
	if a.copies != nil {
		all = append(starting(), r)
	}
	if err := a.withLabels(ctx, all...); err != nil {
		return false, err
	}
	named := labelsIn(r)
	if slices.ContainsFunc(named, func(id string) bool { return slices.Contains(a.labels.NoRoom, id) }) {
		return false, ownlabels.ErrTooMany
	}
	return slices.ContainsFunc(named, a.labels.Makes), nil
}

func (a *attempt) get(ctx context.Context, key rows.Item) (rows.Item, error) {
	return a.tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
}

func (a *attempt) find(id string) (Rule, error) {
	i := slices.IndexFunc(a.rules, func(r Rule) bool { return r.ID == id })
	if i < 0 {
		return Rule{}, ErrNone
	}
	return a.rules[i], nil
}

// had says whether the account has a rule with that ID, even if it can't be read.
func (a *attempt) had(id string) bool { return a.written[id] != nil }

// move puts a rule somewhere in its list, whether or not it was there. It says whether what it is to be beside is there.
func (a *attempt) move(r Rule, to Position) bool {
	list := without(a.order[r.When], r.ID)
	i := len(list)
	switch {
	case to.At == First:
		i = 0
	case to.Before != "":
		i = slices.Index(list, to.Before)
	case to.After != "":
		if i = slices.Index(list, to.After); i >= 0 {
			i++
		}
	}
	if i < 0 {
		return false
	}
	a.count += len(list) + 1 - len(a.order[r.When])
	a.order[r.When] = slices.Insert(list, i, r.ID)
	return true
}

func notBeside(to Position) Mistake {
	if to.Before != "" {
		return Mistake{"/position/before", notThere}
	}
	return Mistake{"/position/after", notThere}
}

func without(ids []string, id string) []string {
	return slices.DeleteFunc(slices.Clone(ids), func(one string) bool { return one == id })
}

// save writes a rule and the order.
func (a *attempt) save(r Rule) error {
	row, err := rowOf(a.account, r)
	if err != nil {
		return err
	}
	a.saveOrder(r.ID)
	a.tx.PutUnread(row)
	return nil
}

// saveOrder writes the row that decides whether this goes through, and the first copy if there is none. The log has only the ID
// of the rule that changed, as it goes to others.
func (a *attempt) saveOrder(changed string) {
	for _, row := range a.copies {
		a.tx.PutUnread(row)
	}
	lists := rows.Item{}
	for when, ids := range a.order {
		lists[when] = listOf(ids...)
	}
	meta := maps.Clone(a.meta)
	meta[order] = &types.AttributeValueMemberM{Value: lists}
	a.tx.Put(meta)
	a.labels.Make(a.tx)
	a.tx.Log(rows.Item{
		"at": rows.Number(a.now().UnixMilli()), "who": rows.Text("user#" + a.user),
		"rules": listOf(changed), "messages": listOf(), "threads": listOf(), "events": listOf(),
	})
}

func listOf(ids ...string) types.AttributeValue {
	values := make([]types.AttributeValue, len(ids)) // never nil, as that would be sent as no value at all
	for i, id := range ids {
		values[i] = rows.Text(id)
	}
	return &types.AttributeValueMemberL{Value: values}
}
