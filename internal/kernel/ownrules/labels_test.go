package ownrules

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
)

// blocked is the starting label that a starting rule names.
var blocked = ownlabels.Starting[0].ID

func (w *world) labels() *ownlabels.Changer {
	return ownlabels.New(w.client, "main", account, "u1", commit.Nobody)
}

// hasLabels checks the names of the account's labels.
func (w *world) hasLabels(when string, want ...string) {
	w.Helper()
	all, err := ownlabels.Read(w.Context(), w.client, "main", account)
	if err != nil {
		w.Fatal(err)
	}
	var names []string
	for _, l := range all {
		names = append(names, l.Name)
	}
	if !slices.Equal(names, want) {
		w.Errorf("%s: the labels are %q, and not %q", when, names, want)
	}
}

// fills gives the account as many labels as it can have, so that none is left to make.
func (w *world) fills() {
	w.Helper()
	for i := range 200 {
		w.label(fmt.Sprintf("lb_%026d", i), true)
	}
}

// older gives the account the rules of one from before this rule, which has never had the label.
func (w *world) older() {
	w.Helper()
	w.has(slices.DeleteFunc(starting(), func(r Rule) bool { return r.ID == "blocked-senders" })...)
}

func TestTheFirstCopyBringsItsLabels(t *testing.T) {
	for name, first := range map[string]func(w *world){
		"a message":           func(w *world) { w.runs() },
		"a change to a rule":  func(w *world) { w.changes("join", Change{Enabled: new(false)}) },
		"a rule of their own": func(w *world) { w.create("a", Position{At: Last}) },
		"a deleted rule": func(w *world) {
			if _, err := w.changer().Delete(w.Context(), "blocked-senders"); err != nil {
				w.Fatal(err)
			}
		},
	} {
		w := newWorld(t, dynamotest.Faults{})
		if r := w.listed("blocked-senders"); r.Problem != "" {
			t.Errorf("%s: before it, the rule has the problem %q, though its label would come with it", name, r.Problem)
		}
		w.hasLabels(name + ": before it")
		first(w)
		w.hasLabels(name, "Blocked")
		if name != "a deleted rule" {
			if r := w.listed("blocked-senders"); r.Problem != "" {
				t.Errorf("%s: after it, the rule has the problem %q", name, r.Problem)
			}
		}
	}
}

// A message has to be stored whatever there is no room for. Nor is that a reason to refuse a change to another rule.
func TestACopyWithNoRoomForItsLabels(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.fills()
	isStopped := func(when string) {
		t.Helper()
		if r := w.listed("blocked-senders"); r.Problem != LabelDeleted {
			t.Errorf("%s: its problem is %q", when, r.Problem)
		}
	}
	isStopped("before the copy")
	log := said(t, func() {
		if ids, _ := w.runs(); slices.Contains(ids, "blocked-senders") || len(ids) != len(startingIDs())-1 {
			t.Errorf("those that run are %q", ids)
		}
	})
	if !strings.Contains(log, "no room") {
		t.Errorf("the log is %q", log)
	}
	isStopped("after the copy")
	w.hasLabels("full")

	w = newWorld(t, dynamotest.Faults{})
	w.fills()
	w.changes("join", Change{Enabled: new(false)})
	isStopped("after a change")

	// Saying that it is from the starting rule asks for the label again.
	if _, err := w.changer().Change(t.Context(), "blocked-senders", Change{From: &From{ID: "blocked-senders", Rev: 1}}); !errors.Is(err, ownlabels.ErrTooMany) {
		t.Errorf("with no room the error is %v", err)
	}
	w = newWorld(t, dynamotest.Faults{})
	w.has(starting()...) // as it is once there is room again
	isStopped("with room")
	if r := w.changes("blocked-senders", Change{From: &From{ID: "blocked-senders", Rev: 1}}); r.Problem != "" {
		t.Errorf("once it asked again its problem is %q", r.Problem)
	}
	w.hasLabels("with room", "Blocked")
}

// An account from before the rule takes it with one call, as "When starting rules change" in RULES.md says.
func TestTakingARuleThatBringsALabel(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.older()
	w.runs()
	w.hasLabels("before")
	r := startingRule("blocked-senders")

	w.changes("join", Change{Steps: r.Steps, From: &From{ID: "blocked-senders", Rev: 1}})
	w.hasLabels("a rule that is changed to be the starting one", "Blocked")

	w = newWorld(t, dynamotest.Faults{})
	w.older()
	w.label("lb_mine", false) // "made up"
	if _, err := w.labels().Create(t.Context(), "k", "blocked"); err != nil {
		t.Fatal(err)
	}
	plain := r
	plain.ID, plain.From = "mine", nil
	if got, err := w.changer().Create(t.Context(), "k0", plain, Position{At: First}); err != nil || got.Problem != LabelDeleted {
		t.Errorf("one that isn't from a starting rule is %+v, with the error %v", got, err)
	}
	w.hasLabels("a rule that isn't from a starting one", "blocked", "made up")
	for range 2 { // the second is a repeat
		if got, err := w.changer().Create(t.Context(), "k1", r, Position{Before: "replies-to-you"}); err != nil || got.Problem != "" || got.From.Edited {
			t.Errorf("the rule is %+v, with the error %v", got, err)
		}
	}
	w.hasLabels("somebody has that name", "blocked", "Blocked 2", "made up")
	w.are("taken", "mine suspect-mail github blocked-senders replies-to-you more-spam join answers back-again")
}

// Putting the rule back never brings back a label that somebody deleted or renamed.
func TestTakingARuleWhoseLabelSomebodyChanged(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.runs()
	r, err := w.changer().Delete(t.Context(), "blocked-senders")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.labels().Rename(t.Context(), blocked, "Nuisance"); err != nil {
		t.Fatal(err)
	}
	if got, err := w.changer().Create(t.Context(), "k1", r, Position{At: First}); err != nil || got.Problem != "" {
		t.Errorf("with its label renamed it is %+v, with the error %v", got, err)
	}
	w.hasLabels("renamed", "Nuisance")
	if _, err := w.changer().Delete(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.labels().Delete(t.Context(), blocked); err != nil {
		t.Fatal(err)
	}
	if got, err := w.changer().Create(t.Context(), "k2", r, Position{At: First}); err != nil || got.Problem != LabelDeleted {
		t.Errorf("with its label deleted it is %+v, with the error %v", got, err)
	}
	w.hasLabels("deleted")
}

func TestTakingARuleWithNoRoomForItsLabel(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.older()
	w.fills()
	before := len(w.stored())
	if _, err := w.changer().Create(t.Context(), "k", startingRule("blocked-senders"), Position{At: First}); !errors.Is(err, ownlabels.ErrTooMany) {
		t.Errorf("the error is %v", err)
	}
	if n := len(w.stored()); n != before {
		t.Errorf("there are %d rows of rules, and there were %d", n, before)
	}
}
