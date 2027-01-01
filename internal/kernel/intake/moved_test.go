package intake

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
)

// hasBoth gives the account these rules for a message that arrives, and those for a thread that moved.
func (w *world) hasBoth(arrives []rules.Rule, moved ...rules.Rule) {
	w.Helper()
	var all []ownrules.Rule
	for when, list := range map[string][]rules.Rule{ownrules.Arrives: arrives, ownrules.Moved: moved} {
		for _, r := range list {
			r.When = when
			all = append(all, ownrules.Of(r))
		}
	}
	w.hasStored(all...)
}

// onMove is a rule for a thread that moved, which looks at the thread first.
func onMove(name string, steps ...rules.Step) rules.Rule {
	return rules.Rule{ID: name, Steps: append([]rules.Step{views(ref("trigger.thread"))}, steps...)}
}

func views(thread any) rules.Step {
	return rules.Step{Run: "thread", Args: map[string]any{"thread": thread}}
}

func when(name, is string, value any) rules.Step {
	return rules.Step{If: []any{name, is, []any{value}}}
}

func theMoved(do, name string, value any) rules.Step {
	return rules.Step{Do: do, Args: map[string]any{"thread": ref("trigger.thread"), name: value}}
}

func putsInPlace(place string) rules.Step {
	return rules.Step{Do: "moveThread", Args: map[string]any{"thread": ref("joinThread.thread"), "place": id(place)}}
}

func TestTheFirstPlaceOfAThreadIsAMove(t *testing.T) {
	flags := theMoved("labelThread", "label", id("flagged"))
	for name, c := range map[string]struct {
		direction contract.Direction
		arrives   []rules.Rule
		movedBy   string
	}{
		"by core":                       {contract.DirectionIn, nil, "core"},
		"by a rule":                     {contract.DirectionIn, []rules.Rule{joining("sorts", putsInPlace("desk"))}, "rule:sorts"},
		"one that the account starts":   {contract.DirectionOut, nil, "core"},
		"with no rules for its message": {contract.DirectionOut, []rules.Rule{joining("sorts", putsInPlace("desk"))}, "core"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.hasBoth(c.arrives, onMove("moved", when("trigger.movedBy", "is", c.movedBy), flags))
			m := said(t, 0, "ana")
			m.envelope.Direction = c.direction
			_, got := w.stores(m)
			w.hasLabels(got.ThreadID, map[string]string{"flagged": "moved"})
		})
	}
}

func TestAMessageThatMovesNothing(t *testing.T) {
	w := newWorld(t)
	_, first := w.stores(said(t, 0, "ana"))
	w.hasBoth([]rules.Rule{joining("joins")}, onMove("moved", theMoved("labelThread", "label", id("flagged"))))
	w.stores(said(t, 1, "ben"))
	w.hasLabels(first.ThreadID, nil)

	w.movedTo(first.ThreadID, "trash") // from where core brings it back
	w.stores(said(t, 2, "ben"))
	w.hasLabels(first.ThreadID, map[string]string{"flagged": "moved"})
}

// The rules see the thread with the message in it, and with what the rules for that did.
func TestWhatTheRulesForAMoveSee(t *testing.T) {
	w := newWorld(t)
	w.hasBoth([]rules.Rule{joining("r", putsOn(id("flagged")), putsInPlace("desk"))}, onMove("moved",
		when("thread.hasUnread", "is", true), when("thread.labels", "contains", id("flagged")), when("thread.place", "is", id("desk")),
		theMoved("setThread", "read", true), views(ref("trigger.thread")), when("thread.hasUnread", "is", false),
		theMoved("unlabelThread", "label", id("flagged")),
	))
	_, got := w.stores(said(t, 0, "ana"))
	w.isRead(got, true, true)
	w.hasLabels(got.ThreadID, nil)
	one := month{1, 0}
	w.checkLists(map[string]month{"desk 2026-12": one, "all 2026-12": one})
}

// The first rule that sets it decides.
func TestTwoRulesThatSetAThread(t *testing.T) {
	for _, read := range []bool{true, false} {
		w := newWorld(t)
		w.hasBoth(nil, onMove("first", theMoved("setThread", "read", read)), onMove("second", theMoved("setThread", "read", !read)))
		_, got := w.stores(said(t, 0, "ana"))
		w.isRead(got, read, read)
	}
}

// What is wrong with a rule ends only that rule.
func TestSetThreadNeedsARead(t *testing.T) {
	w := newWorld(t)
	w.hasBoth(nil, onMove("another", rules.Step{Do: "setThread", Args: map[string]any{"thread": id("other"), "read": true}}),
		onMove("text", theMoved("setThread", "read", "yes"), theMoved("setThread", "read", true)))
	_, got := w.stores(said(t, 0, "ana"))
	w.isRead(got, false, false)
}

// The rules run once. If a move by one of them ran them again, two could move a thread for ever.
func TestAMoveByARuleForAMoveRunsNone(t *testing.T) {
	w := newWorld(t)
	w.hasBoth(nil,
		onMove("back", when("thread.place", "is", id("desk")), theMoved("moveThread", "place", id("inbox"))),
		onMove("there", when("thread.place", "is", id("inbox")), theMoved("moveThread", "place", id("desk"))))
	_, got := w.stores(said(t, 0, "ana"))
	w.isIn(got.ThreadID, "desk", "there", "inbox")
}

func TestARuleForAMoveAndSpam(t *testing.T) {
	flags := theMoved("labelThread", "label", id("flagged"))
	for name, c := range map[string]struct {
		place string
		rule  rules.Rule
	}{
		"moved there":    {"spam", onMove("moved", flags)},
		"moved by it":    {"inbox", onMove("moved", flags, theMoved("moveThread", "place", id("spam")))},
		"by it, earlier": {"inbox", onMove("moved", theMoved("moveThread", "place", id("spam")), flags)},
	} {
		w := newWorld(t)
		w.hasBoth([]rules.Rule{joining("r", putsInPlace(c.place))}, c.rule)
		_, got := w.stores(said(t, 0, "ana"))
		if place := lists.Place(w.rowOf(got.ThreadID)); place != "spam" {
			t.Errorf("%s: it is in %s", name, place)
		}
		w.hasLabels(got.ThreadID, nil)
		if keys := w.rows("K#"); len(keys) != 0 {
			t.Errorf("%s: it has %d keys", name, len(keys))
		}
	}
}

func TestARuleForAMoveCrashes(t *testing.T) {
	modules["crash"] = func(*placing, context.Context, rules.Values) (rules.Values, error) { panic("made up") }
	defer delete(modules, "crash")
	event, _ := ownrules.EventOf(ownrules.Moved)
	i := len(ownrules.Events) - 1
	ownrules.Events[i].Modules = append([]string{"crash"}, event.Modules...)
	defer func() { ownrules.Events[i] = event }()
	w := newWorld(t)
	w.hasBoth([]rules.Rule{joining("r", putsInPlace("desk"))}, onMove("moved", theMoved("setThread", "read", true),
		theMoved("labelThread", "label", id("flagged")), theMoved("moveThread", "place", id("archive")), rules.Step{Run: "crash"}))
	log := logged(t)
	_, got := w.stores(said(t, 0, "ana"))
	if !strings.Contains(log.String(), "the rules crashed") {
		t.Fatal("they didn't crash")
	}
	w.isIn(got.ThreadID, "desk", "r", "")
	w.hasLabels(got.ThreadID, nil)
	w.isRead(got, false, false)
}

func TestARuleForAMoveCannotRead(t *testing.T) {
	failed := errors.New("made up")
	was := modules["thread"]
	modules["thread"] = func(*placing, context.Context, rules.Values) (rules.Values, error) { return nil, failed }
	defer func() { modules["thread"] = was }()
	w := newWorld(t)
	w.hasBoth(nil, onMove("moved"))
	m := said(t, 0, "ana")
	w.upload(m)
	if _, err := w.intake.Commit(t.Context(), commit.Nobody, madeUpType, m.envelope); !errors.Is(err, failed) {
		t.Errorf("the error is %v", err)
	}
	if n := len(w.rows("T#")); n != 0 {
		t.Errorf("there are %d rows of threads", n)
	}
}

// Each label that was there or will be takes room in the transaction, so one that the message's rules took off still counts.
func TestTheMostLabelsWithARuleForAMove(t *testing.T) {
	w := newWorld(t)
	ids := w.makes(10)
	_, got := w.stores(said(t, 0, "ana"))
	row := w.rowOf(got.ThreadID)
	for _, one := range ids[:9] {
		row = lists.PutOn(row, one, "r", 1)
	}
	w.put(row)
	w.hasBoth([]rules.Rule{joining("r", takesOff(id(ids[0])), putsInPlace("desk"))}, onMove("moved", theMoved("labelThread", "label", id(ids[9]))))
	log := logged(t)
	next := said(t, 1, "ana")
	w.stores(next)
	want := map[string]string{}
	for _, one := range ids[1:9] {
		want[one] = "r"
	}
	w.hasLabels(got.ThreadID, want)
	if !strings.Contains(log.String(), "too many") {
		t.Errorf("the log is %q", log)
	}
}

// The rules for the message and those for the move share a transaction, and so also the threads that they can look at.
func TestTheThreadsThatBothListsLookAt(t *testing.T) {
	w := newWorld(t)
	var others []string
	for n := range 3 {
		m := said(t, n, "ana")
		m.envelope.Threading.Joins = nil
		_, got := w.stores(m)
		others = append(others, got.ThreadID)
	}
	isThere := rules.Step{If: []any{"thread.place", "exists"}}
	var looks []rules.Step
	for _, other := range others[:2] {
		looks = append(looks, views(id(other)))
	}
	w.hasBoth([]rules.Rule{joining("r", looks...)},
		onMove("another", views(id(others[2])), isThere, theMoved("labelThread", "label", id("flagged"))),
		onMove("the-same", views(id(others[0])), isThere, theMoved("moveThread", "place", id("desk"))))
	m := said(t, 3, "ana")
	m.envelope.Threading.Joins = nil
	_, got := w.stores(m)
	w.isIn(got.ThreadID, "desk", "the-same", "inbox")
	w.hasLabels(got.ThreadID, nil)
}
