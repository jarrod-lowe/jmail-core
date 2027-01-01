package modify

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func ref(name string) any { return map[string]any{"ref": name} }
func id(name string) any  { return map[string]any{"id": name} }

// onMove gives the account a rule for a thread that moved, above those that it has. It looks at the thread first.
func (w *world) onMove(name string, steps ...ownrules.Step) {
	w.Helper()
	_, err := ownrules.NewChanger(w.client, threadstest.Table, w.account, "u1", commit.Nobody).Create(w.Context(), name,
		ownrules.Rule{ID: name, When: ownrules.Moved, Name: name, Steps: append([]ownrules.Step{views(ref("trigger.thread"))}, steps...)},
		ownrules.Position{At: ownrules.First})
	if err != nil {
		w.Fatal(err)
	}
}

func views(thread any) ownrules.Step {
	return ownrules.Step{Run: "thread", Args: map[string]any{"thread": thread}}
}

func theMoved(do, name string, value any) ownrules.Step {
	return ownrules.Step{Do: do, Args: map[string]any{"thread": ref("trigger.thread"), name: value}}
}

func when(name, is string, value any) ownrules.Step {
	return ownrules.Step{If: []any{name, is, []any{value}}}
}

// by says who put each label on, its place too.
func by(thread lists.Thread) string {
	var all []string
	for _, l := range thread.Labels {
		all = append(all, l.ID+" by "+l.By)
	}
	slices.Sort(all)
	return strings.Join(all, ", ")
}

// The rule "Archived is read" that an account starts with.
func TestArchivedIsRead(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		var ids []string
		for i, place := range places() {
			conversation := "c" + place
			thread := w.arrives(conversation, start, false).ThreadID
			w.arrives(conversation, start.Add(time.Minute), false)
			ids = append(ids, thread)
			change := Change{Thread: thread, Place: place, Arrived: 2}
			for _, what := range []string{"first", "repeat"} {
				if got := w.one(fmt.Sprint("k", i), change); got.Unread != (place != "archive") || got.Place != place {
					t.Errorf("%s, %s: it is in %s, and unread is %t", place, what, got.Place, got.Unread)
				}
			}
		}
		w.check(len(ids)-1, ids...)
		if n := len(w.changesOf()); n != len(ids) {
			t.Errorf("there are %d changes", n)
		}
	})
}

// What somebody marks in the same change counts, and not what a rule says.
func TestAMarkByHandBeatsARule(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		thread := w.arrives("c", start, false).ThreadID
		if got := w.one("k1", Change{Thread: thread, Place: "archive", Read: new(false), Arrived: 1}); !got.Unread { // as it was already
			t.Error("the rule marked it read")
		}
		w.onMove("unread", theMoved("setThread", "read", false))
		if got := w.one("k2", Change{Thread: thread, Place: "desk", Read: new(true), Arrived: 1}); got.Unread {
			t.Error("the rule marked it unread")
		}
		if got := w.one("k3", Change{Thread: thread, Place: "now", Arrived: 1}); !got.Unread {
			t.Error("the rule didn't mark it unread")
		}
		w.check(1, thread)
	})
}

// A move with the place and the mark that were there undoes an archiving, with the rule too.
func TestUndoOfWhatARuleMarked(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		thread := w.arrives("c", start, false).ThreadID
		gone := w.one("k1", Change{Thread: thread, Place: "archive", Arrived: 1})
		if back := w.one("k2", Change{Thread: thread, Place: gone.Labels[0].From, Read: new(false), Arrived: 1}); back.Place != "inbox" || !back.Unread {
			t.Errorf("it is in %s, and unread is %t", back.Place, back.Unread)
		}
		w.check(1, thread)
	})
}

// The rules see what else the same change did by hand, and can't undo it.
func TestTheRulesForAMoveSeeLabelsByHand(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		labels := w.makes(2)
		thread := w.arrives("c", start, false).ThreadID
		w.onMove("r", when("trigger.movedBy", "is", "you"), when("thread.labels", "contains", id("flagged")),
			theMoved("labelThread", "label", id(labels[0])), theMoved("unlabelThread", "label", id("flagged")))
		got := w.one("k1", Change{Thread: thread, Place: "desk", PutOn: []string{"flagged"}, Arrived: 1})
		if want := "desk by you, flagged by you, " + labels[0] + " by r"; by(got) != want {
			t.Errorf("it has %s, and not %s", by(got), want)
		}
		w.check(1, thread)
		w.onMove("r2", theMoved("labelThread", "label", id(labels[1])))
		if got := w.one("k2", Change{Thread: thread, Place: "spam", Arrived: 1}); by(got) != "flagged by you, "+labels[0]+" by r, spam by you" {
			t.Errorf("in spam it has %s", by(got))
		}
		w.check(1, thread)
	})
}

// All that the change takes off still counts, as each has a row in the transaction.
func TestTheMostLabelsWithARuleForAMove(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := newWorld(t, "a1", table)
	ids := w.makes(10)
	thread := w.said("c", in, start).ThreadID
	w.one("k1", Change{Thread: thread, PutOn: ids[:9]})
	w.onMove("r", theMoved("labelThread", "label", id(ids[9])))
	if got := w.one("k2", Change{Thread: thread, Place: "desk", TakeOff: ids[:1], Arrived: 1}); len(got.Labels) != 9 {
		t.Errorf("it has %s", by(got))
	}
	if got := w.one("k3", Change{Thread: thread, Place: "now", Arrived: 1}); len(got.Labels) != 10 {
		t.Errorf("with room for it, it has %s", by(got))
	}
	w.check(1, thread)
}

// A move by a rule is as any other: the timer goes, and it is the rule's. It doesn't run the rules again.
func TestAMoveByARuleForAMove(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		thread := w.arrives("c", start, false).ThreadID
		w.onMove("back", when("thread.place", "is", id("desk")), theMoved("moveThread", "place", id("now")))
		w.onMove("sorts", when("thread.place", "is", id("now")), theMoved("moveThread", "place", id("desk")))
		got := w.one("k1", Change{Thread: thread, Place: "now", Timer: until(friday), Arrived: 1})
		hasTimer(t, "a rule", got, "desk", "")
		if got.Labels[0].By != "sorts" || got.Labels[0].From != "now" || !got.Unread {
			t.Errorf("it has %+v, and unread is %t", got.Labels, got.Unread)
		}
		w.check(1, thread)
	})
}

// With what the rules for each thread add, fewer threads fit in a transaction, and the rest go in others.
func TestManyThreadsWithARuleForAMove(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := newWorld(t, "a1", table)
	for i, label := range w.makes(4) {
		w.onMove(fmt.Sprint("r", i), theMoved("labelThread", "label", id(label)))
	}
	ids := w.many(30)
	had := len(table.Requests())
	for i, got := range w.do("k1", forEach(ids, Change{Place: "archive", Arrived: 1})...) {
		if got.Thread.Place != "archive" || got.Thread.Unread || len(got.Thread.Labels) != 5 {
			t.Errorf("thread %d is %+v", i, got.Thread)
		}
	}
	if sizes := transactions(table.Requests()[had:]); slices.Max(sizes) > 100 || len(sizes) < 4 {
		t.Errorf("the transactions have %v rows", sizes)
	}
	w.check(0, ids...)
}

// An email arrives while the rules for a move run. The change starts again with it there, so no rule marks read what it
// didn't see.
func TestAMessageInTheMiddleOfTheRulesForAMove(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	var hook atomic.Pointer[func(string)]
	w := newWorld(t, "a1", dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if f := hook.Load(); f != nil {
			(*f)(fmt.Sprint(r.Body))
		}
		return table.Answer(r)
	}))
	other := w.arrives("d", start, false).ThreadID
	thread := w.arrives("c", start, false).ThreadID
	w.onMove("slow", views(id(other)))
	runs := 0
	var arrives func(string)
	arrives = func(body string) {
		if strings.Contains(body, text(rows.ThreadKey("a1", other)[rows.PK])) && strings.Contains(body, "Key") {
			if runs++; runs == 1 {
				hook.Store(nil)
				w.arrives("c", start.Add(time.Minute), false)
				hook.Store(&arrives)
			}
		}
	}
	hook.Store(&arrives)
	got := w.one("k1", Change{Thread: thread, Place: "archive", Arrived: 1})
	hook.Store(nil)
	if runs < 2 {
		t.Fatalf("the rules ran %d times", runs)
	}
	if got.Place != "inbox" || got.Labels[0].By != "back-again" || !got.Unread || got.Arrived != 2 {
		t.Errorf("it is in %s, by %s, and unread is %t", got.Place, got.Labels[0].By, got.Unread)
	}
	w.check(2, thread, other)
}
