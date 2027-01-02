package ownlabels

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// needs saves a change that needs these labels, and gives what was missing.
func (w *world) needs(ids ...string) Missing {
	w.Helper()
	var found Missing
	if err := commit.New(w.client, "main", account, w.heard).Do(w.Context(), func(ctx context.Context, tx *commit.Tx) (err error) {
		if found, err = MissingIn(ctx, tx, w.client, "main", account, ids...); err != nil {
			return err
		}
		found.Make(tx)
		tx.Log(rows.Item{"threads": listOf(rows.Text("t1"))})
		return nil
	}); err != nil {
		w.Fatal(err)
	}
	return found
}

func TestTheStartingLabelsAreLikeAnyOther(t *testing.T) {
	id := regexp.MustCompile(`^lb_[a-z2-7]{26}$`) // as the API's document has it
	had := map[string]bool{}
	for _, l := range Starting {
		if tidy, err := clean(l.Name); err != nil || tidy != l.Name || !id.MatchString(l.ID) || had[l.ID] {
			t.Errorf("%+v can't be a label", l)
		}
		had[l.ID] = true
	}
	w := newWorld(t, dynamotest.Faults{})
	blocked := Starting[0].ID
	if found := w.needs("lb_other", blocked); !found.Makes(blocked) || found.Makes("lb_other") || len(found.NoRoom) != 0 {
		t.Errorf("what is missing is %+v", found)
	}
	w.heard.Expect(t, "a label is made", "a1/t1", "a1/")
	w.has("made", "Blocked")
	if found := w.needs(blocked); found.Makes(blocked) {
		t.Error("it is made twice")
	}
	w.heard.Expect(t, "nothing is missing", "a1/t1")

	label, err := w.changer().Rename(t.Context(), blocked, "Nuisance")
	if err != nil || label.Name != "Nuisance" {
		t.Fatalf("with another name it is %+v, with the error %v", label, err)
	}
	w.needs(blocked)
	w.has("renamed", "Nuisance")
	if err := w.changer().Delete(t.Context(), blocked); err != nil {
		t.Fatal(err)
	}
	w.needs(blocked)
	w.has("deleted")
	if _, err := w.changer().Restore(t.Context(), blocked, ""); err != nil {
		t.Fatal(err)
	}
	w.has("restored", "Nuisance")
}

func TestAStartingLabelWhoseNameIsTaken(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.create("k1", "BLOCKED")
	w.create("k2", "blocked 2")
	gone := w.create("k3", "Blocked 3")
	if err := w.changer().Delete(t.Context(), gone.ID); err != nil {
		t.Fatal(err)
	}
	w.needs(Starting[0].ID)
	w.has("two names are taken", "BLOCKED", "blocked 2", "Blocked 3")
}

func TestNoRoomForAStartingLabel(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	for i := range most {
		w.create("k"+strconv.Itoa(i), "label "+strconv.Itoa(i))
	}
	blocked := Starting[0].ID
	read, err := ReadMissing(t.Context(), w.client, "main", account, blocked)
	if err != nil {
		t.Fatal(err)
	}
	for _, found := range []Missing{read, w.needs(blocked)} {
		if found.Makes(blocked) || !slices.Equal(found.NoRoom, []string{blocked}) {
			t.Errorf("what is missing is %+v", found)
		}
	}
	if n := len(w.rows("#LABELS")); n != most+1 {
		t.Errorf("there are %d rows", n)
	}
}

// Two changes at once that need one label make it once, and neither fails.
func TestAStartingLabelThatTwoNeedAtOnce(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	tries := 0
	err := commit.New(w.client, "main", account, commit.Nobody).Do(t.Context(), func(ctx context.Context, tx *commit.Tx) error {
		found, err := MissingIn(ctx, tx, w.client, "main", account, Starting[0].ID)
		if err != nil {
			return err
		}
		if tries++; tries == 1 {
			w.needs(Starting[0].ID)
		}
		if found.Makes(Starting[0].ID) != (tries == 1) {
			t.Errorf("try %d makes it is %v", tries, tries != 1)
		}
		found.Make(tx)
		tx.Log(rows.Item{})
		return nil
	})
	if err != nil || tries != 2 {
		t.Errorf("after %d tries the error is %v", tries, err)
	}
	w.has("once", "Blocked")
}
