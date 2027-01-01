package modify

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const friday, saturday = "2027-01-08", "2027-01-09"

// until is a timer that a person set for 7 am on a day in New Zealand, when the thread goes to now. It is none for no day.
func until(day string) *lists.Timer {
	if day == "" {
		return nil
	}
	at, err := time.Parse(time.DateOnly, day)
	if err != nil {
		panic(err)
	}
	return timerAt(at.Add(-6*time.Hour), map[string]any{"next": rules.ID("now")})
}

func timerAt(at time.Time, values map[string]any) *lists.Timer {
	timer, _ := lists.NewTimer(at, lists.ByYou, values, start)
	return timer
}

// hasTimer fails unless the thread has a timer for this day, or none for no day.
func hasTimer(t *testing.T, what string, got lists.Thread, place, day string) {
	t.Helper()
	if got.Place != place || !got.Timer.Is(until(day)) {
		t.Errorf("%s: the thread is in %s, with the timer %+v", what, got.Place, got.Timer)
	}
}

// all are the IDs of the threads that are in neither trash nor spam.
func (w *world) all() (ids []string) {
	w.Helper()
	for _, row := range w.partition("L#all") {
		_, id, _ := strings.Cut(text(row[rows.SK]), "#")
		ids = append(ids, id)
	}
	return ids
}

// The done-when of step 6.12: moving a thread clears its timer, and an undo brings back both.
func TestAMoveClearsTheTimer(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		n := 0
		change := func(what string, c Change, place, day string) lists.Thread {
			t.Helper()
			n++
			c.Thread, c.Arrived = id, 1
			got := w.one(fmt.Sprint("k", n), c)
			hasTimer(t, what, got, place, day)
			w.check(1, id)
			return got
		}
		change("put off", Change{Place: "day", Timer: until(friday)}, "day", friday)
		gone := change("archived", Change{Place: "archive", Read: new(false)}, "archive", "")
		change("undone", Change{Place: gone.Labels[0].From, Timer: until(friday)}, "day", friday)
		change("put off again", Change{Place: "day", Timer: until(saturday)}, "day", saturday)
		change("the same place", Change{Place: "day"}, "day", saturday)
		change("moved with one", Change{Place: "desk", Timer: until(saturday)}, "desk", saturday)
		change("flagged", Change{PutOn: []string{"flagged"}}, "desk", saturday)
		change("read, and unread", Change{Read: new(false)}, "desk", saturday)
		same := change("another day", Change{Timer: until(friday)}, "desk", friday)
		if again := change("the same day", Change{Timer: until(friday)}, "desk", friday); again.Rev != same.Rev {
			t.Error("the same timer changed the thread")
		}
		got := w.one("values", Change{Thread: id, Timer: timerAt(until(friday).At, map[string]any{"what": "a"})})
		if want := timerAt(until(friday).At, map[string]any{"what": "a"}); got.Rev == same.Rev || !got.Timer.Is(want) {
			t.Errorf("with other values the timer is %+v", got.Timer)
		}
		none := change("cleared", Change{ClearTimer: true}, "desk", "")
		if again := change("cleared again", Change{ClearTimer: true}, "desk", ""); again.Rev != none.Rev {
			t.Error("clearing no timer changed the thread")
		}
		change("with a label", Change{PutOn: []string{"flagged"}, Timer: until(friday)}, "desk", friday)
		change("moved and cleared", Change{Place: "now", ClearTimer: true}, "now", "")
		change("in the trash", Change{Place: "trash", Timer: until(friday)}, "trash", friday)
		change("out of it", Change{Place: "inbox"}, "inbox", "")
	})
}

// Only a message that moves the thread clears its timer.
func TestAMessageAndATimer(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		for name, c := range map[string]struct {
			place     string
			automatic bool
			to, day   string
		}{
			"an answer":             {"day", false, "now", ""},
			"an automatic reply":    {"day", true, "day", friday},
			"one that moves it not": {"inbox", false, "inbox", friday},
		} {
			for _, known := range []bool{true, false} {
				conversation := fmt.Sprint(name, known)
				id := w.arrives(conversation, start, false).ThreadID
				put := Change{Thread: id, Place: c.place, Timer: until(friday), Arrived: 1}
				if known { // the message comes after the change. Otherwise before, and the person hadn't seen it
					w.one(conversation, put)
				}
				w.arrives(conversation, start.Add(time.Minute), c.automatic)
				if !known {
					w.one(conversation, put)
				}
				shown, err := lists.Show(w.account, w.row(rows.ThreadKey(w.account, id)))
				if err != nil {
					t.Fatal(err)
				}
				hasTimer(t, conversation, shown, c.to, c.day)
			}
		}
		ids := w.all()
		w.check(len(ids), ids...)
	})
}

// A change that is refused sets and clears nothing.
func TestARefusedChangeLeavesTheTimer(t *testing.T) {
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	id := w.said("c", in, start).ThreadID
	w.one("k1", Change{Thread: id, Timer: until(friday)})
	ids := w.makes(10)
	for key, c := range map[string]Change{
		"a conflict":      {Thread: id, Place: "trash", Timer: until(saturday), Arrived: 0},
		"too many labels": {Thread: id, Timer: until(saturday), PutOn: ids},
		"both cleared":    {Thread: id, ClearTimer: true, PutOn: ids},
	} {
		got := w.do(key, c)[0]
		if !got.Conflict && !got.TooManyLabels {
			t.Errorf("%s: it wasn't refused", key)
		}
		hasTimer(t, key, *got.Thread, "inbox", friday)
	}
	w.check(1, id)
}

// A repeat changes nothing, whatever became of the thread since.
func TestARepeatOfATimer(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		put := Change{Thread: id, Place: "day", Timer: until(friday), Arrived: 1}
		w.one("k1", put)
		w.one("k2", Change{Thread: id, Place: "now", Arrived: 1})
		hasTimer(t, "a repeat", w.one("k1", put), "now", "")
		w.check(1, id)
	})
}

// These are the most rows that putting threads off can change: no two share a month, all are unread, and each had another time.
func TestTheMostThreadsPutOff(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := newWorld(t, "a1", table)
	ids := w.many(30)
	w.do("k1", forEach(ids, Change{Timer: until(friday)})...)
	had := len(table.Requests())
	w.do("k2", forEach(ids, Change{Place: "day", Timer: until(saturday), Arrived: 1})...)
	// The key, the log, the rules, and for each thread: itself, a row and a month in each of four lists, and the old time and the new one.
	if got := transactions(table.Requests()[had:]); !slices.Equal(got, []int{91, 91, 91, 69}) {
		t.Errorf("the transactions have %v rows", got)
	}
	w.check(30, ids...)
}

// A rule's timer for a message that the person hadn't seen takes the place of theirs, as it would if the message came after it.
// But no rule for a move does, as the rules for that run on what the person did.
func TestTheTimersOfRulesAndOfAPerson(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		sets := func(thread, what string) []ownrules.Step {
			return []ownrules.Step{
				{Run: "times", Args: map[string]any{"from": ref("trigger.now"), "timeZone": "UTC", "plusDays": 7.0}},
				{Do: "setTimer", Args: map[string]any{"thread": ref(thread), "at": ref("times.time"), "what": what}},
			}
		}
		w.onMove("moved", sets("trigger.thread", "moved")...)
		known := w.said("c", in, start).ThreadID
		put := Change{Thread: known, Place: "desk", Timer: until(friday), Arrived: 1}
		hasTimer(t, "theirs", w.one("k1", put), "desk", friday)
		if got := w.one("k2", Change{Thread: known, Place: "now", Arrived: 1}).Timer; got == nil || got.By != "moved" || got.Values["what"] != "moved" {
			t.Errorf("with none of theirs, the timer is %+v", got)
		}
		if got := w.one("k3", Change{Thread: known, Place: "desk", ClearTimer: true, Arrived: 1}).Timer; got == nil || got.By != "moved" {
			t.Errorf("with theirs cleared, the timer is %+v", got)
		}

		changer := ownrules.NewChanger(w.client, threadstest.Table, w.account, "u1", commit.Nobody)
		if _, err := changer.Delete(t.Context(), "moved"); err != nil {
			t.Fatal(err)
		}
		message := ownrules.Step{Run: "message", Args: map[string]any{"message": ref("trigger.message")}}
		_, err := changer.Create(t.Context(), "arrives",
			ownrules.Rule{ID: "arrives", When: ownrules.Arrives, Name: "Arrives", Steps: append([]ownrules.Step{message}, sets("message.thread", "arrived")...)},
			ownrules.Position{After: "join"})
		if err != nil {
			t.Fatal(err)
		}
		came := start.Add(time.Hour)
		unseen := w.arrives("d", came, true).ThreadID
		got := w.one("k4", Change{Thread: unseen, Place: "desk", Timer: until(friday)})
		want := &lists.Timer{At: came.AddDate(0, 0, 7), By: "arrives", Values: map[string]any{"what": "arrived"}}
		if got.Place != "desk" || !got.Timer.Is(want) {
			t.Errorf("for a message that they hadn't seen, it is in %s with the timer %+v, and not %+v", got.Place, got.Timer, want)
		}
		w.check(2, known, unseen)
	})
}

// Several people set, change and clear a thread's timer as they move it and mail arrives. However they race, it has one row at
// most, as the thread says.
func TestTimersAtOnce(t *testing.T) {
	everywhere(t, dynamotest.Faults{Conflict: 0.05}, func(t *testing.T, w *world) {
		for n := range 20 {
			c := fmt.Sprint("c", n)
			id := w.said(c, in, start).ThreadID
			w.one(c, Change{Thread: id, Place: "day", Timer: until(friday), Arrived: 1})
			var group sync.WaitGroup
			for i, change := range []Change{
				{Timer: until(saturday)}, {Place: "archive", Read: new(false)}, {ClearTimer: true}, {Place: "desk", Timer: until(friday)},
			} {
				group.Go(func() {
					change.Thread, change.Arrived = id, 2
					if _, err := w.modifier().Do(t.Context(), fmt.Sprint(c, "-", i), []Change{change}); err != nil {
						t.Error(err)
					}
				})
			}
			group.Go(func() { w.said(c, in, start.Add(time.Minute)) })
			group.Wait()
		}
		ids := w.all()
		if len(ids) != 20 {
			t.Errorf("there are %d threads", len(ids))
		}
		w.check(20, ids...)
	})
}

// A rule of the account that moves the thread clears the timer too.
func TestARuleThatMovesClearsTheTimer(t *testing.T) {
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	value := func(name string) any { return map[string]any{"ref": name} }
	id := w.arrives("c", start, false).ThreadID
	w.one("k1", Change{Thread: id, Place: "desk", Timer: until(friday), Arrived: 1})
	_, err := ownrules.NewChanger(w.client, threadstest.Table, w.account, "u1", commit.Nobody).Create(t.Context(), "k",
		ownrules.Rule{ID: "mine", When: ownrules.Arrives, Name: "Mine", Steps: []ownrules.Step{
			{Run: "message", Args: map[string]any{"message": value("trigger.message")}},
			{If: []any{"message.automatic", "is", []any{true}}},
			{Do: "moveThread", Args: map[string]any{"thread": value("message.thread"), "place": map[string]any{"id": "archive"}}},
		}}, ownrules.Position{Before: "answers"})
	if err != nil {
		t.Fatal(err)
	}
	w.arrives("c", start.Add(time.Minute), true)
	shown, err := lists.Show(w.account, w.row(rows.ThreadKey(w.account, id)))
	if err != nil {
		t.Fatal(err)
	}
	hasTimer(t, "a rule", shown, "archive", "")
	w.check(1, id)
}
