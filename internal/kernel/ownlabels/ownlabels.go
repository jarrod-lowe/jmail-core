// Package ownlabels keeps the labels that people make for an account. "Labels" in ORGANISING.md says what one is. Core's own
// are in the package labels, and aren't stored. The package modify puts them on threads.
//
// Its errors never have a label's name in them, so they can be logged.
package ownlabels

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	most    = 200   // labels in an account, with the deleted ones, which stay until step 6.5
	longest = 60    // characters in a name
	start   = "lb_" // of each ID, so that it is never that of one of core's own, or META
)

// The names of the parts of a label's row.
const (
	name    = "name"
	deleted = "deleted" // when it was deleted, in milliseconds. It isn't there otherwise
)

var (
	// ErrName is the error for a name that no label can have.
	ErrName = errors.New("a label can't have that name")
	// ErrTaken is the error for a name that another label has.
	ErrTaken = errors.New("another label has that name")
	// ErrNone is the error for a label that isn't there.
	ErrNone = errors.New("there is no such label")
	// ErrTooMany is the error if the account has as many labels as it can.
	ErrTooMany = errors.New("the account can't have more labels")
)

// Label is a label that a person made.
type Label struct {
	ID, Name string
	Deleted  time.Time // or zero if it isn't
}

// Read gives an account's labels, less the deleted ones, in the order of their names. Capital letters make no difference to
// that, and labels that are still equal are in the order of their IDs.
func Read(ctx context.Context, client *dynamodb.Client, table, account string) ([]Label, error) {
	found, err := read(ctx, client, table, account)
	if err != nil {
		return nil, err
	}
	labels := make([]Label, 0, len(found))
	for _, row := range found {
		if row[deleted] == nil {
			labels = append(labels, show(row))
		}
	}
	sortByName(labels)
	return labels, nil
}

// IsID says whether an ID could be that of such a label.
func IsID(id string) bool { return strings.HasPrefix(id, start) }

// Find gives those of these labels that are there, by their IDs. The deleted ones are among them.
func Find(ctx context.Context, client *dynamodb.Client, table, account string, ids ...string) (map[string]Label, error) {
	keys := make([]rows.Item, len(ids))
	for i, id := range ids {
		keys[i] = rows.LabelKey(account, id)
	}
	labels := map[string]Label{}
	for some := range slices.Chunk(keys, rows.MaxBatch) {
		found, err := rows.ReadBatch(ctx, client, table, some, []string{rows.SK, name, deleted})
		if err != nil {
			return nil, fmt.Errorf("some labels: %w", err)
		}
		for _, row := range found {
			labels[text(row[rows.SK])] = show(row)
		}
	}
	return labels, nil
}

// IsThere says whether there is such a label that isn't deleted. The change that asks doesn't rely on it.
func IsThere(ctx context.Context, tx *commit.Tx, account, id string) (bool, error) {
	key := rows.LabelKey(account, id)
	if err := tx.Fetch(ctx, []rows.Item{key}); err != nil {
		return false, err
	}
	row := tx.Fetched(key)
	return row != nil && row[deleted] == nil, nil
}

// MustBeThere fails with ErrNone if there is no such label, or if it is deleted. The change that asks is saved only if
// that is still so.
func MustBeThere(ctx context.Context, tx *commit.Tx, account, id string) error {
	key := rows.LabelKey(account, id)
	row, err := tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
	if err == nil && (row == nil || row[deleted] != nil) {
		err = ErrNone
	}
	return err
}

// read gives the rows of all the labels, with the deleted ones.
func read(ctx context.Context, client *dynamodb.Client, table, account string) ([]rows.Item, error) {
	pages := dynamodb.NewQueryPaginator(client, &dynamodb.QueryInput{
		TableName:                 &table,
		KeyConditionExpression:    aws.String(rows.PK + " = :pk"),
		ExpressionAttributeValues: rows.Item{":pk": rows.Text(rows.LabelsPartition(account))},
		ConsistentRead:            aws.Bool(true),
	})
	var found []rows.Item
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("read an account's labels: %w", err)
		}
		found = append(found, page.Items...)
	}
	return slices.DeleteFunc(found, func(row rows.Item) bool { return !strings.HasPrefix(text(row[rows.SK]), start) }), nil
}

func show(row rows.Item) Label {
	label := Label{ID: text(row[rows.SK]), Name: text(row[name])}
	if at, ok := row[deleted].(*types.AttributeValueMemberN); ok {
		ms, _ := strconv.ParseInt(at.Value, 10, 64) // core wrote it
		label.Deleted = time.UnixMilli(ms).UTC()
	}
	return label
}

func sortByName(labels []Label) {
	names := make(map[string]string, len(labels)) // each folded only once, as startup waits for this
	for _, l := range labels {
		names[l.ID] = folded(l.Name)
	}
	slices.SortFunc(labels, func(a, b Label) int {
		return cmp.Or(cmp.Compare(names[a.ID], names[b.ID]), cmp.Compare(a.ID, b.ID))
	})
}

// folded is the same for two names that differ only in capital letters, or in how Unicode writes the same character. It is
// Unicode's canonical caseless match (D145 in chapter 3 of its standard).
func folded(name string) string {
	return norm.NFD.String(cases.Fold().String(norm.NFD.String(name)))
}

// clean gives a name as it is stored: in NFC, with no space around it, and one space for each run of white space in it.
func clean(given string) (string, error) {
	tidy := strings.Join(strings.Fields(norm.NFC.String(given)), " ")
	if tidy == "" || !utf8.ValidString(tidy) || utf8.RuneCountInString(tidy) > longest || strings.ContainsFunc(tidy, unicode.IsControl) {
		return "", ErrName
	}
	return tidy, nil
}

// Changer changes the labels of one account.
type Changer struct {
	client         *dynamodb.Client
	table, account string
	user           string // the ID of the person who asks
	listeners      commit.Listeners
	now            func() time.Time
}

// New makes a Changer. The client's credentials are what limit it to the account. The listeners hear that labels changed.
//
// Its methods fail with commit.ErrConflict if they lost to other changes every time. After any error that isn't that or one
// of this package's, the change may have been made, and the method can be called again.
func New(client *dynamodb.Client, table, account, user string, listeners commit.Listeners) *Changer {
	return &Changer{client: client, table: table, account: account, user: user, listeners: listeners, now: time.Now}
}

// Create makes a label. The key is the client's own for the request. If this account had the same request with it in the last
// 24 hours, nothing changes, and it gives the label that was made then as it is now, which may be deleted. It fails with
// repeats.ErrKeyUsed if that was another request.
func (c *Changer) Create(ctx context.Context, key, given string) (Label, error) {
	wanted, err := clean(given)
	if err != nil {
		return Label{}, err
	}
	request, err := repeats.Hash(struct{ Call, Name string }{"labels", wanted})
	if err != nil {
		return Label{}, err
	}
	var label Label
	err = c.change(ctx, func(ctx context.Context, a *attempt) error {
		// This comes after the labels were read. So if an earlier one of the same request made the label just then, and its
		// name seems taken, this knows of that request.
		before, err := a.get(ctx, rows.RequestKey(c.account, key))
		if err != nil {
			return err
		}
		repeat, err := repeats.Is(before, request, c.now())
		if err != nil {
			return err
		}
		if repeat {
			row, err := a.get(ctx, rows.LabelKey(c.account, text(before[made])))
			if err == nil && row == nil {
				err = errors.New("the label of a repeated request isn't there")
			}
			label = show(row)
			return err
		}
		if a.isTaken(wanted, "") {
			return ErrTaken
		}
		if len(a.labels) >= most {
			return ErrTooMany
		}
		row := rows.LabelKey(c.account, start+strings.ToLower(rand.Text()))
		row[name] = rows.Text(wanted)
		label = show(row)
		kept := repeats.Row(c.account, key, request, c.now())
		kept[made] = rows.Text(label.ID)
		a.tx.Put(kept)
		a.save(row)
		return nil
	})
	return orNone(label, err)
}

// made is, in the row of a request, the ID of the label that it made.
const made = "label"

// Rename gives a label another name. A deleted one isn't there.
func (c *Changer) Rename(ctx context.Context, id, given string) (Label, error) {
	wanted, err := clean(given)
	if err != nil {
		return Label{}, err
	}
	return c.changeOne(ctx, id, func(a *attempt, row rows.Item) (bool, error) {
		switch {
		case row[deleted] != nil:
			return false, ErrNone
		case text(row[name]) == wanted:
			return false, nil
		case a.isTaken(wanted, id):
			return false, ErrTaken
		}
		row[name] = rows.Text(wanted)
		return true, nil
	})
}

// Delete marks a label as deleted, and changes no thread. One that is deleted already keeps its time.
func (c *Changer) Delete(ctx context.Context, id string) error {
	_, err := c.changeOne(ctx, id, func(_ *attempt, row rows.Item) (bool, error) {
		if row[deleted] != nil {
			return false, nil
		}
		row[deleted] = rows.Number(c.now().UnixMilli())
		return true, nil
	})
	return err
}

// Restore brings a deleted label back, with the name that it had, or with another if one is given. It fails with ErrTaken if
// a label has taken that name meanwhile. One that isn't deleted stays as it is, whatever name is given.
func (c *Changer) Restore(ctx context.Context, id, given string) (Label, error) {
	wanted := ""
	if given != "" {
		var err error
		if wanted, err = clean(given); err != nil {
			return Label{}, err
		}
	}
	return c.changeOne(ctx, id, func(a *attempt, row rows.Item) (bool, error) {
		if row[deleted] == nil {
			return false, nil
		}
		if wanted != "" {
			row[name] = rows.Text(wanted)
		}
		if a.isTaken(text(row[name]), id) {
			return false, ErrTaken
		}
		delete(row, deleted)
		return true, nil
	})
}

// changeOne changes the row of a label, if change says that it did, and gives the label as it then is.
func (c *Changer) changeOne(ctx context.Context, id string, change func(a *attempt, row rows.Item) (bool, error)) (Label, error) {
	var label Label
	err := c.change(ctx, func(_ context.Context, a *attempt) error {
		i := slices.IndexFunc(a.labels, func(row rows.Item) bool { return text(row[rows.SK]) == id })
		if i < 0 {
			return ErrNone
		}
		row := maps.Clone(a.labels[i])
		changed, err := change(a, row)
		if err != nil {
			return err
		}
		if changed {
			a.save(row)
		}
		label = show(row)
		return nil
	})
	return orNone(label, err)
}

func orNone(label Label, err error) (Label, error) {
	if err != nil {
		return Label{}, err
	}
	return label, nil
}

// attempt is one attempt at a transaction, with the labels that it goes by, the deleted ones too.
type attempt struct {
	*Changer
	tx     *commit.Tx
	labels []rows.Item
}

// change makes one change to the labels. A commit can't check a query, so every change writes the row beside the labels, and
// reads that first. If another change goes through after that, this one starts again, so what it saves goes by the labels as
// they are. The query must never come before that read.
func (c *Changer) change(ctx context.Context, decide func(context.Context, *attempt) error) error {
	return commit.New(c.client, c.table, c.account, c.listeners).Do(ctx, func(ctx context.Context, tx *commit.Tx) error {
		a := &attempt{Changer: c, tx: tx}
		if _, err := a.get(ctx, rows.LabelsKey(c.account)); err != nil {
			return err
		}
		var err error
		if a.labels, err = read(ctx, c.client, c.table, c.account); err != nil {
			return err
		}
		return decide(ctx, a)
	})
}

func (a *attempt) get(ctx context.Context, key rows.Item) (rows.Item, error) {
	return a.tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
}

// isTaken says whether another label than this one has the name. The name of a deleted one is free.
func (a *attempt) isTaken(wanted, id string) bool {
	wanted = folded(wanted)
	return slices.ContainsFunc(a.labels, func(row rows.Item) bool {
		return row[deleted] == nil && text(row[rows.SK]) != id && folded(text(row[name])) == wanted
	})
}

// save writes the row of a label, and the one beside the labels, which decides whether this goes through. The log has only
// the label's ID, as it goes to others.
func (a *attempt) save(row rows.Item) {
	a.tx.PutUnread(row)
	a.tx.Put(rows.LabelsKey(a.account))
	a.tx.Log(rows.Item{
		"at": rows.Number(a.now().UnixMilli()), "who": rows.Text("user#" + a.user),
		"labels": listOf(row[rows.SK]), "messages": listOf(), "threads": listOf(), "events": listOf(),
	})
}

func listOf(values ...types.AttributeValue) types.AttributeValue {
	if values == nil {
		values = []types.AttributeValue{} // nil would be sent as no value at all
	}
	return &types.AttributeValueMemberL{Value: values}
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}
