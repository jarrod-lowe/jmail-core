package ownlabels

import (
	"context"
	_ "embed"
	"encoding/json/v2"
	"slices"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

//go:embed starting.json
var startingFile []byte

// StartingLabel is a label that a starting rule names, so its ID is the same in every account.
type StartingLabel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Starting are all of them. An account gets one with the first rule that needs it, and from then on it is like any that somebody
// made. Only a test changes this.
var Starting = mustRead(startingFile)

func mustRead(data []byte) []StartingLabel {
	var found []StartingLabel
	if err := json.Unmarshal(data, &found, json.RejectUnknownMembers(true)); err != nil {
		panic("the starting labels can't be read") // the tests read the same file
	}
	return found
}

// Missing are the starting labels that an account has never had, of those that something needs.
type Missing struct {
	// NoRoom are the IDs of those that the account has no room for.
	NoRoom []string
	made   []rows.Item
	meta   rows.Item
}

// ReadMissing gives those of these labels that the account would get if something that needs them was saved now.
func ReadMissing(ctx context.Context, client *dynamodb.Client, table, account string, ids ...string) (Missing, error) {
	return missing(ctx, client, table, account, ids, func() error { return nil })
}

// MissingIn is ReadMissing for a change, which can then Make them. If any is missing, the change is saved only if nobody
// changes the account's labels meanwhile.
func MissingIn(ctx context.Context, tx *commit.Tx, client *dynamodb.Client, table, account string, ids ...string) (Missing, error) {
	return missing(ctx, client, table, account, ids, func() error {
		key := rows.LabelsKey(account)
		_, err := tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
		return err
	})
}

// missing calls first before it reads what the answer goes by. One that is deleted or has another name isn't missing, and a row of
// a label stays once it is there. So if none is missing, nothing has to be checked.
func missing(
	ctx context.Context, client *dynamodb.Client, table, account string, ids []string, first func() error,
) (Missing, error) {
	wanted := slices.DeleteFunc(slices.Clone(Starting), func(l StartingLabel) bool { return !slices.Contains(ids, l.ID) })
	if len(wanted) == 0 {
		return Missing{}, nil
	}
	ids = nil
	for _, l := range wanted {
		ids = append(ids, l.ID)
	}
	had, err := Find(ctx, client, table, account, ids...)
	if err != nil || len(had) == len(wanted) {
		return Missing{}, err
	}
	if err := first(); err != nil {
		return Missing{}, err
	}
	all, err := read(ctx, client, table, account)
	if err != nil {
		return Missing{}, err
	}
	found := Missing{meta: rows.LabelsKey(account)}
	for _, l := range wanted {
		if slices.ContainsFunc(all, func(row rows.Item) bool { return text(row[rows.SK]) == l.ID }) {
			continue
		}
		if len(all) >= most {
			found.NoRoom = append(found.NoRoom, l.ID)
			continue
		}
		row := rows.LabelKey(account, l.ID)
		free := l.Name
		for n := 2; isTaken(all, free, l.ID); n++ {
			free = l.Name + " " + strconv.Itoa(n)
		}
		row[name] = rows.Text(free)
		all, found.made = append(all, row), append(found.made, row)
	}
	return found, nil
}

// Makes says whether a label is one that Make makes.
func (m Missing) Makes(id string) bool {
	return slices.ContainsFunc(m.made, func(row rows.Item) bool { return text(row[rows.SK]) == id })
}

// Make adds the labels to the change that they were read in, and to its log, which has to come after this.
func (m Missing) Make(tx *commit.Tx) {
	if len(m.made) == 0 {
		return
	}
	for _, row := range m.made {
		tx.PutUnread(row)
		tx.AlsoChanged(text(row[rows.SK]))
	}
	tx.Put(m.meta)
}
