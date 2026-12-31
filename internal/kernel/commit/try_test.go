package commit

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func operations(table *dynamotest.Table, name string) (found []dynamotest.Request) {
	for _, r := range table.Requests() {
		if r.Operation == name {
			found = append(found, r)
		}
	}
	return found
}

// tried adds parts of so many rows each, until one doesn't fit, and gives how many did.
func tried(t *testing.T, tx *Tx, rowsEach int, body string) (parts int) {
	t.Helper()
	for ; ; parts++ {
		fits, err := tx.Try(func() error {
			for n := range rowsEach {
				sk := strconv.Itoa(parts) + "-" + strconv.Itoa(n)
				get(t, tx, "P", sk)
				tx.Put(item("P", sk, "body", body))
			}
			tx.Add("P", "sum", map[string]int64{"n": 1})
			return nil
		})
		must(t, err)
		if !fits {
			return parts
		}
	}
}

// A part that doesn't fit leaves nothing behind: no row, no condition, and nothing in a sum that it shares with the others.
func TestWhatDoesNotFitIsNotDone(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	c, _ := committer(table.Server)
	do(t, c, func(tx *Tx) {
		if n := tried(t, tx, 10, ""); n != 9 { // with the sum and the log, that is 92 rows
			t.Errorf("%d parts fit", n)
		}
		tx.Log(nil)
	})
	if sent := operations(table, "TransactWriteItems"); len(sent) != 1 || len(sent[0].Body["TransactItems"].([]any)) != 92 {
		t.Error("the transaction isn't one of 92 rows")
	}
	all := scan(t, c.client, tableName)
	if len(all) != 92 || num(all[key{"P", "sum"}], "n") != "9" {
		t.Errorf("there are %d rows, and the sum is %s", len(all), num(all[key{"P", "sum"}], "n"))
	}
}

// Exactly 100 rows fit, with the log.
func TestTheMostRowsFit(t *testing.T) {
	c, _ := committer(dynamotest.NewTable(t, dynamotest.Faults{}).Server)
	do(t, c, func(tx *Tx) {
		if n := tried(t, tx, 1, ""); n != 98 {
			t.Errorf("%d parts of a row fit, beside the sum and the log", n)
		}
		tx.Log(nil)
	})
}

func TestRowsThatAreTooBigTogether(t *testing.T) {
	c, _ := committer(dynamotest.NewTable(t, dynamotest.Faults{}).Server)
	do(t, c, func(tx *Tx) {
		if n := tried(t, tx, 1, strings.Repeat("x", 330_000)); n != 10 {
			t.Errorf("%d of the biggest rows fit in 4 MB", n)
		}
		tx.Log(nil)
	})
}

func TestAPartThatFails(t *testing.T) {
	c, _ := committer(dynamotest.NewTable(t, dynamotest.Faults{}).Server)
	broken := errors.New("broken")
	err := c.Do(t.Context(), func(_ context.Context, tx *Tx) error {
		_, err := tx.Try(func() error { return broken })
		return err
	})
	if !errors.Is(err, broken) {
		t.Errorf("the error is %v", err)
	}
}

// Rows fetched together are as those that Get reads itself: only what Get gives is a condition, and each attempt reads again.
func TestFetch(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	c, waits := committer(table.Server)
	do(t, c, func(tx *Tx) {
		tx.PutUnread(item("P", "a", "is", "old"))
		tx.PutUnread(item("P", "b"))
		tx.Log(nil)
	})
	had := len(operations(table, "GetItem"))
	do(t, c, func(tx *Tx) {
		must(t, tx.Fetch(t.Context(), []rows.Item{item("P", "a"), item("P", "b"), item("P", "none"), item("P", "a")}))
		a, none := get(t, tx, "P", "a"), get(t, tx, "P", "none")
		if none != nil {
			t.Error("a row that isn't there was found")
		}
		if len(*waits) == 0 { // others change both after they are read
			do(t, c, func(other *Tx) {
				get(t, other, "P", "a")
				other.Put(item("P", "a", "is", "newer"))
				other.PutUnread(item("P", "b"))
				other.Log(nil)
			})
			had++
		}
		a["was"] = a["is"]
		tx.Put(a)
		tx.Put(item("P", "none"))
		tx.Log(nil)
	})
	if n := len(operations(table, "GetItem")); n != had {
		t.Errorf("%d rows were read one by one, though they had been fetched", n-had)
	}
	if len(*waits) != 1 || str(scan(t, c.client, tableName)[key{"P", "a"}], "was") != "newer" {
		t.Errorf("the change started again %d times, or lost the other", len(*waits))
	}
	sent := operations(table, "TransactWriteItems")
	if n := len(sent[len(sent)-1].Body["TransactItems"].([]any)); n != 3 {
		t.Errorf("the transaction has %d rows, not the two that it relies on and the log", n)
	}
}
