package intake

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// inDays works out a time, as a rule would.
func inDays(from string, days float64) rules.Step {
	return rules.Step{Run: "times", Args: map[string]any{"from": ref(from), "timeZone": "UTC", "plusDays": days}}
}

// setsTimer sets one for the time that inDays gave, with these values.
func setsTimer(thread any, values map[string]any) rules.Step {
	args := map[string]any{"thread": thread, "at": ref("times.time")}
	for name, value := range values {
		args[name] = value
	}
	return rules.Step{Do: "setTimer", Args: args}
}

func timesOut(values map[string]any) rules.Step { return setsTimer(ref("joinThread.thread"), values) }

// afterDays is the timer that this rule set, for so many days from now.
func afterDays(days int, by string, values map[string]any) *lists.Timer {
	timer, _ := lists.NewTimer(now.AddDate(0, 0, days), by, values, now)
	return timer
}

// hasTimer fails unless the thread has this timer, and one row for it, or none.
func (w *world) hasTimer(what, thread string, want *lists.Timer) {
	w.Helper()
	if got := lists.TimerOf(w.rowOf(thread)); !got.Is(want) {
		w.Errorf("%s: the timer is %+v, and not %+v", what, got, want)
	}
	var due []string
	for _, row := range w.rows("DUE") {
		due = append(due, text(row[rows.SK]))
	}
	if want == nil && due != nil || want != nil && !reflect.DeepEqual(due, []string{text(rows.DueKey("a1", want.At, thread)[rows.SK])}) {
		w.Errorf("%s: the rows are %q", what, due)
	}
}

func TestARuleSetsATimer(t *testing.T) {
	values := map[string]any{"what": "newsletter", "next": id("archive"), "extraWeek": false, "times": 2.0}
	kept := map[string]any{"what": "newsletter", "next": rules.ID("archive"), "extraWeek": false, "times": 2.0}
	week, sets := inDays("trigger.now", 7), timesOut(values)
	long := strings.Repeat("a", 501)
	for name, c := range map[string]struct {
		rules []rules.Rule
		want  *lists.Timer
	}{
		"with values":      {[]rules.Rule{joining("r", week, sets)}, afterDays(7, "r", kept)},
		"with none":        {[]rules.Rule{joining("r", week, timesOut(nil))}, afterDays(7, "r", nil)},
		"before a move":    {[]rules.Rule{joining("r", week, sets, putsInPlace("desk"))}, afterDays(7, "r", kept)},
		"after a move":     {[]rules.Rule{joining("r", week, putsInPlace("desk"), sets)}, afterDays(7, "r", kept)},
		"a later move":     {[]rules.Rule{joining("r", week, sets), joining("r2", putsInPlace("desk"))}, afterDays(7, "r", kept)},
		"the first counts": {[]rules.Rule{joining("r", week, sets), joining("r2", inDays("trigger.now", 1), timesOut(nil))}, afterDays(7, "r", kept)},
		"one in the past":  {[]rules.Rule{joining("r", inDays("trigger.now", -3), timesOut(nil))}, afterDays(-3, "r", nil)},
		"the furthest":     {[]rules.Rule{joining("r", inDays("trigger.now", 400), timesOut(nil))}, afterDays(400, "r", nil)},
		"one too far ahead": {
			[]rules.Rule{joining("r", inDays("trigger.now", 401), timesOut(nil)), joining("r2", week, timesOut(nil))}, afterDays(7, "r2", nil),
		},
		"a text too long": {
			[]rules.Rule{joining("r", week, timesOut(map[string]any{"what": long})), joining("r2", week, timesOut(nil))}, afterDays(7, "r2", nil),
		},
		"an unusable time":    {[]rules.Rule{joining("r", inDays("trigger.now", 0.5), timesOut(nil))}, nil},
		"a missing value":     {[]rules.Rule{joining("r", week, timesOut(map[string]any{"what": ref("findThread.inSpam")}))}, nil},
		"a list as one":       {[]rules.Rule{joining("r", week, timesOut(map[string]any{"at": "2027-01-08"})), joining("r2", week, timesOut(nil))}, afterDays(7, "r2", nil)},
		"another thread":      {[]rules.Rule{joining("r", week, setsTimer(id("another"), nil))}, nil},
		"before it is in one": {[]rules.Rule{{ID: "r", Steps: []rules.Step{week, setsTimer(id("new"), nil)}}, joining("r2")}, nil},
		"what the next one sees": {[]rules.Rule{joining("r", week, sets),
			{ID: "r2", Steps: []rules.Step{{Run: "message", Args: map[string]any{"message": ref("trigger.message")}},
				{Run: "timer", Args: map[string]any{"thread": ref("message.thread")}}, {Run: "thread", Args: map[string]any{"thread": ref("message.thread")}},
				when("timer.what", "is", "newsletter"), when("timer.by", "is", "rule:r"), when("thread.timer", "is", true),
				{Do: "setMessage", Args: map[string]any{"message": ref("trigger.message"), "read": true}}}}}, afterDays(7, "r", kept)},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.has(c.rules...)
			_, got := w.stores(said(t, 0, "ana"))
			w.hasTimer(name, got.ThreadID, c.want)
			if name == "what the next one sees" {
				w.isRead(got, true, true)
			}
		})
	}
}

// A message changes the timer that a thread has only if a rule sets one or moves the thread.
func TestAMessageInAThreadWithATimer(t *testing.T) {
	week := inDays("trigger.now", 7)
	for name, c := range map[string]struct {
		rule rules.Rule
		want func(had *lists.Timer) *lists.Timer
	}{
		"nothing":             {joining("r"), func(had *lists.Timer) *lists.Timer { return had }},
		"a move":              {joining("r", putsInPlace("desk")), func(*lists.Timer) *lists.Timer { return nil }},
		"another timer":       {joining("r", week, timesOut(nil)), func(*lists.Timer) *lists.Timer { return afterDays(7, "r", nil) }},
		"another, and a move": {joining("r", week, timesOut(nil), putsInPlace("desk")), func(*lists.Timer) *lists.Timer { return afterDays(7, "r", nil) }},
		"the same as it had": {joining("r", rules.Step{Run: "timer", Args: map[string]any{"thread": ref("joinThread.thread")}},
			rules.Step{Do: "setTimer", Args: map[string]any{"thread": ref("joinThread.thread"), "at": ref("timer.at"), "what": ref("timer.what")}}),
			func(had *lists.Timer) *lists.Timer { return &lists.Timer{At: had.At, By: "r", Values: had.Values} }},
		"gone after a move": {joining("r", putsInPlace("desk"), rules.Step{Run: "timer", Args: map[string]any{"thread": ref("joinThread.thread")}},
			rules.Step{If: []any{"timer.at", "missing"}}, week, timesOut(nil)), func(*lists.Timer) *lists.Timer { return afterDays(7, "r", nil) }},
	} {
		w := newWorld(t)
		w.has(joining("first", inDays("trigger.now", 3), timesOut(map[string]any{"what": "a"})))
		_, first := w.stores(said(t, 0, "ana"))
		had := afterDays(3, "first", map[string]any{"what": "a"})
		w.hasTimer("at first", first.ThreadID, had)
		w.has(c.rule)
		_, got := w.stores(said(t, 1, "ana"))
		if got.ThreadID != first.ThreadID {
			t.Fatal("it is in another thread")
		}
		w.hasTimer(name, got.ThreadID, c.want(had))
	}
}

// Nothing that the rules decided before core's own crashed counts.
func TestACrashSetsNoTimer(t *testing.T) {
	modules["crash"] = func(*placing, context.Context, rules.Values) (rules.Values, error) { panic("made up") }
	defer delete(modules, "crash")
	after(t, rules.Rule{ID: "crash", Steps: []rules.Step{{Run: "crash"}}})
	w := newWorld(t)
	w.has(joining("r", inDays("trigger.now", 7), timesOut(nil)))
	row, got := w.stores(said(t, 0, "ana"))
	w.hasTimer("a crash", got.ThreadID, nil)
	if timer := lists.TimerOf(w.again(got.ThreadID, "desk", needed(row))); timer != nil {
		t.Errorf("on a move, the timer is %+v", timer)
	}
}

// Somebody moves a thread, and hadn't seen its messages. To the rules, now is when each came, whenever the move is.
func TestTheTimerOfAMessageThatSomebodyHadNotSeen(t *testing.T) {
	w := newWorld(t)
	m := said(t, 0, "ana")
	m.envelope.SortAt = now.Add(-36 * time.Hour)
	row, got := w.stores(m)
	w.has(joining("r", inDays("trigger.now", 7), timesOut(map[string]any{"what": "a"})))
	timer := lists.TimerOf(w.again(got.ThreadID, "archive", needed(row)))
	if want := (&lists.Timer{At: time.UnixMilli(m.envelope.SortAt.AddDate(0, 0, 7).UnixMilli()), By: "r", Values: map[string]any{"what": "a"}}); !timer.Is(want) {
		t.Errorf("the timer is %+v, and not %+v", timer, want)
	}
	// The same message, with no time that can be read.
	old := needed(row)
	delete(old, "sortAt")
	if timer = lists.TimerOf(w.again(got.ThreadID, "archive", old)); timer == nil || !timer.At.Equal(now.Truncate(time.Millisecond).AddDate(0, 0, 7)) {
		t.Errorf("without its time, the timer is %+v", timer)
	}
}

// comes runs these rules for a thread whose timer came, and gives its row before that and after.
func (w *world) comes(own ownrules.Lists, timer *lists.Timer) (before, after rows.Item) {
	w.Helper()
	before = lists.WithTimer(lists.Move(rows.ThreadKey("a1", "t"), "day", lists.ByYou, 1), timer)
	w.must(commit.New(dynamodb.NewFromConfig(w.aws.Config()), "main", "a1", commit.Nobody).Do(w.Context(), func(ctx context.Context, tx *commit.Tx) (err error) {
		after, err = AtItsTime(ctx, tx, own, "a1", "t", before, now)
		return err
	}))
	return before, after
}

func TestTheTimerWhenItsTimeComes(t *testing.T) {
	looks := rules.Step{Run: "timer", Args: map[string]any{"thread": ref("trigger.thread")}}
	same := func(name string, value any) rules.Step { return when(name, "is", value) }
	moves := func(place any) rules.Step { return theMoved("moveThread", "place", place) }
	again := func(values map[string]any) []rules.Step {
		return []rules.Step{inDays("trigger.now", 7), setsTimer(ref("trigger.thread"), values)}
	}
	with := func(steps []rules.Step, more ...rules.Step) []rules.Step {
		return append(append([]rules.Step{}, steps...), more...)
	}
	came := afterDays(-1, "r0", map[string]any{"what": "a", "next": rules.ID("desk")})
	flags := theMoved("labelThread", "label", id("flagged"))
	for name, c := range map[string]struct {
		rules, moved []rules.Step // a rule each
		place        string
		timer        *lists.Timer
		flagged      bool
	}{
		"it is gone":              {[]rules.Step{looks}, nil, "day", nil, false},
		"where its value says":    {[]rules.Step{looks, moves(ref("timer.next"))}, nil, "desk", nil, false},
		"a value that it hasn't":  {[]rules.Step{looks, moves(ref("timer.place"))}, nil, "day", nil, false},
		"a value of another kind": {[]rules.Step{looks, moves(ref("timer.what"))}, nil, "day", nil, false},
		"read after a move":       {[]rules.Step{moves(id("archive")), looks, same("timer.what", "a"), same("timer.by", "rule:r0"), flags}, nil, "archive", nil, true},
		"read after another is set": {
			with(again(map[string]any{"what": "b"}), looks, same("timer.what", "a"), flags), nil, "day", afterDays(7, "r", map[string]any{"what": "b"}), true,
		},
		"with no move":    {again(nil), nil, "day", afterDays(7, "r", nil), false},
		"and a move":      {with(again(nil), moves(id("desk"))), nil, "desk", afterDays(7, "r", nil), false},
		"none for a move": {[]rules.Step{moves(id("desk"))}, []rules.Step{looks, {If: []any{"timer.at", "missing"}}, flags}, "desk", nil, true},
		"the new one for a move": {
			with(again(map[string]any{"what": "b"}), moves(id("desk"))), []rules.Step{looks, same("timer.what", "b"), flags}, "desk", afterDays(7, "r", map[string]any{"what": "b"}), true,
		},
		"set by a rule for a move":      {[]rules.Step{moves(id("desk"))}, again(nil), "desk", afterDays(7, "m", nil), false},
		"another by a rule for a move":  {with(again(nil), moves(id("desk"))), again(map[string]any{"what": "c"}), "desk", afterDays(7, "m", map[string]any{"what": "c"}), false},
		"cleared by a rule for a move":  {with(again(nil), moves(id("desk"))), []rules.Step{moves(id("archive"))}, "archive", nil, false},
		"kept by a rule that sets both": {[]rules.Step{moves(id("desk"))}, with(again(nil), moves(id("archive"))), "archive", afterDays(7, "m", nil), false},
	} {
		own := ownrules.Lists{ownrules.TimeComes: {{ID: "r", Steps: c.rules}}, ownrules.Moved: {{ID: "m", Steps: c.moved}}}
		before, after := newWorld(t).comes(own, came)
		if got := lists.TimerOf(after); lists.Place(after) != c.place || !got.Is(c.timer) || lists.Has(after, "flagged") != c.flagged {
			t.Errorf("%s: it is in %s, with the timer %+v, and flagged is %t", name, lists.Place(after), got, lists.Has(after, "flagged"))
		}
		if !lists.TimerOf(before).Is(came) {
			t.Errorf("%s: the row from before changed", name)
		}
	}
}

// What a person set in the same change as the move stands, and no rule for the move sets another. But a move by one clears it.
func TestTheTimerOfAPersonAndTheRulesForAMove(t *testing.T) {
	yours := afterDays(3, lists.ByYou, map[string]any{"what": "a"})
	set := []rules.Step{inDays("trigger.now", 7), setsTimer(ref("trigger.thread"), nil)}
	before := lists.Move(rows.ThreadKey("a1", "t"), "inbox", lists.ByCore, 1)
	moved := lists.Move(before, "desk", lists.ByYou, 2)
	for name, c := range map[string]struct {
		timer *lists.Timer // in the same change
		rule  []rules.Step
		want  *lists.Timer
	}{
		"theirs":    {yours, set, yours},
		"none":      {nil, set, afterDays(7, "m", nil)},
		"two moves": {yours, []rules.Step{theMoved("moveThread", "place", id("archive"))}, nil},
	} {
		w := newWorld(t)
		w.must(commit.New(dynamodb.NewFromConfig(w.aws.Config()), "main", "a1", commit.Nobody).Do(t.Context(), func(ctx context.Context, tx *commit.Tx) error {
			after, err := Moved{Account: "a1", Thread: "t", Before: before, After: lists.WithTimer(moved, c.timer), Looked: map[string]bool{}, Timed: c.timer != nil, At: now}.
				Run(ctx, tx, ownrules.Lists{ownrules.Moved: {{ID: "m", Steps: c.rule}}})
			if got := lists.TimerOf(after); !got.Is(c.want) {
				t.Errorf("%s: the timer is %+v", name, got)
			}
			return err
		}))
	}
}

// A timer that comes and one that goes are 2 rows more than all else that a message changes, and "Commits" in DATA-MODEL.md has them.
func TestTheRowsOfATimer(t *testing.T) {
	timer := func(days float64) []rules.Step { return []rules.Step{inDays("trigger.now", days), timesOut(nil)} }
	sizes := map[string]int{}
	for name, steps := range map[string][]rules.Step{"kept": nil, "the same time": timer(3), "another time": timer(4)} {
		w := newWorld(t)
		w.has(joining("first", timer(3)...))
		w.stores(said(t, 0, "ana"))
		w.has(joining("r", steps...))
		had := len(w.table.Requests())
		w.stores(said(t, 1, "ana"))
		sizes[name] = mostRows(w.table.Requests()[had:])
	}
	if sizes["the same time"] != sizes["kept"] || sizes["another time"] != sizes["kept"]+2 {
		t.Errorf("the transactions have %v rows", sizes)
	}
}

// A timer on a thread that a rule puts in spam is as any other.
func TestATimerInSpam(t *testing.T) {
	w := newWorld(t)
	w.has(joining("r", putsInPlace("spam"), inDays("trigger.now", 7), timesOut(nil)))
	m := said(t, 0, "ana")
	m.envelope.Direction = contract.DirectionIn
	_, got := w.stores(m)
	w.hasTimer("in spam", got.ThreadID, afterDays(7, "r", nil))
}
