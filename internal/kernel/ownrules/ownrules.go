// Package ownrules keeps the rules of an account, which are what runs for its mail. "Rules" in RULES.md says what one is, and
// the package rules has the engine. An account starts with a copy of the starting rules, and nothing changes that copy but the
// account's people. Core's own rules, which run after them, are in the package rules, and aren't stored.
//
// The copy is made when something first needs it, so an account from before there were copies gets one too. Until then, Read
// gives what it would be.
//
// Nothing here logs or gives an error with more of a rule in it than its ID, as people write them.
package ownrules

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// The triggers of rules.
const (
	Arrives   = "message.arrives" // for each message that arrives
	Saved     = "message.saved"   // for each message that a person saves
	TimeComes = "time.comes"      // for each thread whose timer has come
	Moved     = "thread.moved"    // for each thread whose place has changed, whoever changed it
)

// The names of the parts of the rows.
const (
	order = "order" // the IDs of the rules of each trigger, in the order that they run
	rule  = "rule"  // a rule, as JSON
)

// Rule is a rule in the form that it is stored, which is that of the API. "The stored form" in RULES.md describes it.
type Rule struct {
	ID          string `json:"id"`
	When        string `json:"when"`
	Name        string `json:"name"`
	Description string `json:"description,omitzero"`
	Enabled     *bool  `json:"enabled,omitzero"` // only in one that was turned off, or on again
	From        *From  `json:"from,omitzero"`    // only in a copy of a starting rule
	Steps       []Step `json:"steps"`

	// Problem says what jmail stops the rule for, if anything. It is worked out each time, and never stored.
	Problem string `json:"-"`
}

// LabelDeleted is the Problem of a rule that names a label that is deleted or gone. Such a rule doesn't run.
const LabelDeleted = "labelDeleted"

// From says which starting rule a rule is a copy of, or was last compared with.
type From struct {
	ID     string `json:"id"`
	Rev    int    `json:"rev"`
	Edited bool   `json:"edited"` // whether its steps differ from that version's. Core works it out, whoever sets the rest
}

// Step is a rules.Step that is written with only what it has.
type Step struct {
	Run  string         `json:"run,omitzero"`
	If   []any          `json:"if,omitzero"`
	Do   string         `json:"do,omitzero"`
	Stop bool           `json:"stop,omitzero"`
	Args map[string]any `json:"args,omitzero"`
}

// IsOn says whether the rule runs.
func (r Rule) IsOn() bool { return r.Enabled == nil || *r.Enabled }

// Of is a rule of the engine in the stored form.
func Of(r rules.Rule) Rule {
	steps := make([]Step, len(r.Steps))
	for i, s := range r.Steps {
		steps[i] = Step(s)
	}
	return Rule{ID: r.ID, When: r.When, Name: r.Name, Description: r.Description, Steps: steps}
}

// engines is the rule as the engine takes it.
func (r Rule) engines() rules.Rule {
	steps := make([]rules.Step, len(r.Steps))
	for i, s := range r.Steps {
		steps[i] = rules.Step(s)
	}
	return rules.Rule{ID: r.ID, When: r.When, Name: r.Name, Description: r.Description, Steps: steps}
}

// List is the rules of one trigger, in the order that they run, with those that are off.
type List struct {
	When  string
	Rules []Rule
}

// Read gives every list of the account, the empty ones too. If the account has no copy yet, it gives what that would be, and
// writes nothing.
func Read(ctx context.Context, client *dynamodb.Client, table, account string) ([]List, error) {
	stored, err := read(ctx, client, table, account)
	if err != nil {
		return nil, err
	}
	key := rows.RulesKey(account)
	i := slices.IndexFunc(stored, func(row rows.Item) bool { return text(row[rows.SK]) == text(key[rows.SK]) })
	var meta rows.Item
	if i >= 0 {
		meta = stored[i]
	}
	var added ownlabels.Missing
	if meta == nil {
		if added, err = ownlabels.ReadMissing(ctx, client, table, account, labelsIn(starting()...)...); err != nil {
			return nil, err
		}
	}
	lists := make([]List, len(Events))
	for i, event := range Events {
		when := event.When
		found := startingFor(when)
		if meta != nil {
			found = inOrder(ctx, meta, stored, when)
		}
		if err := withProblems(ctx, client, table, account, found, added); err != nil {
			return nil, err
		}
		lists[i] = List{When: when, Rules: found}
	}
	return lists, nil
}

// withProblems sets the Problem of each of these rules. It reads labels only if a rule names one. Those that the same change makes
// count as there.
func withProblems(
	ctx context.Context, client *dynamodb.Client, table, account string, all []Rule, added ownlabels.Missing,
) error {
	own, err := ownlabels.Find(ctx, client, table, account, labelsIn(all...)...)
	if err != nil {
		return err
	}
	for i := range all {
		if slices.ContainsFunc(labelsIn(all[i]), func(id string) bool { return !isThere(own, id) && !added.Makes(id) }) {
			all[i].Problem = LabelDeleted
		}
	}
	return nil
}

// Lists are rules by their trigger, in the order that they run.
type Lists map[string][]rules.Rule

// Running gives the rules that are on and have no Problem. The change that asks is saved only if they are still the account's
// rules. If the account has no copy of the starting rules, that change makes it, with the labels that they name. One that the
// account has no room for is left out, so the rule that names it has a Problem.
//
// It isn't checked again that the labels that they name are still there. If one is deleted or restored at the same moment, the
// change is as if it had come just before that.
func Running(
	ctx context.Context, tx *commit.Tx, client *dynamodb.Client, table, account string,
) (Lists, error) {
	// A commit can't check a query. Every change to the rules writes this row, so it has to be read before them.
	key := rows.RulesKey(account)
	meta, err := tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
	if err != nil {
		return nil, err
	}
	if meta == nil {
		all := starting()
		copies, err := Items(account, all)
		if err != nil {
			return nil, err
		}
		tx.Put(copies[0])
		for _, row := range copies[1:] {
			tx.PutUnread(row)
		}
		added, err := ownlabels.MissingIn(ctx, tx, client, table, account, labelsIn(all...)...)
		if err != nil {
			return nil, err
		}
		added.Make(tx)
		if len(added.NoRoom) > 0 {
			slog.WarnContext(ctx, "an account has no room for the labels of its starting rules", "labels", added.NoRoom)
		}
		return running(ctx, client, table, account, all, added)
	}
	stored, err := read(ctx, client, table, account)
	if err != nil {
		return nil, err
	}
	var found []Rule
	for _, event := range Events {
		found = append(found, inOrder(ctx, meta, stored, event.When)...)
	}
	return running(ctx, client, table, account, slices.DeleteFunc(found, func(r Rule) bool { return !r.IsOn() }), ownlabels.Missing{})
}

// running gives those of these rules that have no Problem.
func running(
	ctx context.Context, client *dynamodb.Client, table, account string, all []Rule, added ownlabels.Missing,
) (Lists, error) {
	if err := withProblems(ctx, client, table, account, all, added); err != nil {
		return nil, err
	}
	lists := Lists{}
	for _, r := range all {
		if r.Problem == "" {
			lists[r.When] = append(lists[r.When], r.engines())
		}
	}
	return lists, nil
}

// starting is the copy that an account is given.
func starting() []Rule {
	copies := make([]Rule, len(rules.Starting))
	for i, r := range rules.Starting {
		copies[i] = Of(r.Rule)
		copies[i].From = &From{ID: r.ID, Rev: r.Rev}
	}
	return copies
}

func startingFor(when string) []Rule {
	return slices.DeleteFunc(starting(), func(r Rule) bool { return r.When != when })
}

// Items are the rows of an account that has these rules, in this order. The first is the one that every change writes.
func Items(account string, all []Rule) ([]rows.Item, error) {
	meta, ids := rows.RulesKey(account), map[string][]types.AttributeValue{}
	items := []rows.Item{meta}
	for _, r := range all {
		item, err := rowOf(account, r)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
		ids[r.When] = append(ids[r.When], rows.Text(r.ID))
	}
	lists := rows.Item{}
	for when, list := range ids {
		lists[when] = &types.AttributeValueMemberL{Value: list}
	}
	meta[order] = &types.AttributeValueMemberM{Value: lists}
	return items, nil
}

// rowOf is the row of a rule.
func rowOf(account string, r Rule) (rows.Item, error) {
	data, err := json.Marshal(r, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("the rule %s can't be written", r.ID) // the cause could have a part of it
	}
	row := rows.RuleKey(account, r.ID)
	row[rule] = rows.Text(string(data))
	return row, nil
}

// read gives all rows of the account's rules.
func read(ctx context.Context, client *dynamodb.Client, table, account string) ([]rows.Item, error) {
	pages := dynamodb.NewQueryPaginator(client, &dynamodb.QueryInput{
		TableName:                 &table,
		KeyConditionExpression:    aws.String(rows.PK + " = :pk"),
		ExpressionAttributeValues: rows.Item{":pk": rows.Text(rows.RulesPartition(account))},
		ConsistentRead:            aws.Bool(true),
	})
	var found []rows.Item
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("read an account's rules: %w", err)
		}
		found = append(found, page.Items...)
	}
	return found, nil
}

// inOrder gives the rules of one trigger. One that can't be read is left out and logged, as mail has to be stored whatever is
// wrong with a rule. That is also so of one that isn't there, as when the rules changed between two reads.
func inOrder(ctx context.Context, meta rows.Item, stored []rows.Item, when string) []Rule {
	written := make(map[string]string, len(stored))
	for _, row := range stored {
		written[text(row[rows.SK])] = text(row[rule])
	}
	lists, _ := meta[order].(*types.AttributeValueMemberM)
	if lists == nil {
		slog.ErrorContext(ctx, "the order of an account's rules can't be read, so none of them runs")
		return nil
	}
	list, _ := lists.Value[when].(*types.AttributeValueMemberL)
	if list == nil {
		return nil
	}
	found := make([]Rule, 0, len(list.Value))
	for _, id := range list.Value {
		var r Rule
		if json.Unmarshal([]byte(written[text(id)]), &r, json.RejectUnknownMembers(true)) != nil {
			slog.ErrorContext(ctx, "a stored rule can't be read, so it is left out", "rule", text(id))
			continue
		}
		found = append(found, r)
	}
	return found
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}
