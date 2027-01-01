package intake

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/awstest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func (w *world) changer() *ownlabels.Changer {
	return ownlabels.New(w.intake.dynamo, "main", "a1", "u1", commit.Nobody)
}

// makes makes labels of the account's own, and gives their IDs.
func (w *world) makes(count int) (ids []string) {
	w.Helper()
	for n := range count {
		label, err := w.changer().Create(w.Context(), fmt.Sprint("label", n), fmt.Sprint("label ", n))
		w.must(err)
		ids = append(ids, label.ID)
	}
	return ids
}

func putsOn(label any) rules.Step   { return labelStep("labelThread", label) }
func takesOff(label any) rules.Step { return labelStep("unlabelThread", label) }

func labelStep(action string, label any) rules.Step {
	return rules.Step{Do: action, Args: map[string]any{"thread": ref("joinThread.thread"), "label": label}}
}

// joining is a rule with these steps below those that put the message in the thread of its conversation.
func joining(name string, steps ...rules.Step) rules.Rule {
	message := map[string]any{"message": ref("trigger.message")}
	return rules.Rule{ID: name, Steps: append([]rules.Step{
		{Run: "findThread", Args: message},
		{Do: "joinThread", Args: map[string]any{"message": ref("trigger.message"), "thread": ref("findThread.thread")}},
	}, steps...)}
}

// by says who put each label on a thread, less its place.
func by(thread rows.Item) map[string]string {
	found := map[string]string{}
	for _, id := range lists.Others(thread) {
		found[id] = text(fields(fields(thread["labels"])[id])["by"])
	}
	return found
}

func (w *world) hasLabels(thread string, want map[string]string) {
	w.Helper()
	if got := by(w.rowOf(thread)); fmt.Sprint(got) != fmt.Sprint(want) {
		w.Errorf("the labels are %v, not %v", got, want)
	}
}

// logged gives what the test logs, until it ends.
func logged(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&b, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	return &b
}

func TestARuleLabelsANewThread(t *testing.T) {
	w := newWorld(t)
	label := w.makes(1)[0]
	w.has(joining("r", putsOn(id(label)), putsOn(id("flagged"))))
	_, got := w.stores(said(t, 0, "ana"))
	w.hasLabels(got.ThreadID, map[string]string{label: "r", "flagged": "r"})
	if at := w.number(fields(fields(w.rowOf(got.ThreadID)["labels"])[label])["at"]).Int64(); at != now.UnixMilli() {
		t.Errorf("it is from %d", at)
	}
	one := month{1, 1}
	w.checkLists(map[string]month{
		"inbox 2026-12": one, "all 2026-12": one, "unread 2026-12": one, "flagged 2026-12": one, label + " 2026-12": one,
	})
}

func TestWhatRulesCanDoWithLabels(t *testing.T) {
	const you = lists.ByYou
	put := func(label, by string) func(rows.Item) rows.Item {
		return func(thread rows.Item) rows.Item { return lists.PutOn(thread, label, by, 1) }
	}
	takeOff := func(label string) func(rows.Item) rows.Item {
		return func(thread rows.Item) rows.Item { return lists.TakeOff(put(label, "r0")(thread), label, you) }
	}
	for name, c := range map[string]struct {
		was    []func(rows.Item) rows.Item // of the account's own labels, lb_D is deleted
		rules  []rules.Rule
		want   map[string]string
		skips  string // what is logged
		inSpam bool
	}{
		"one that is on stays as it is": {[]func(rows.Item) rows.Item{put("lb_A", you)}, []rules.Rule{joining("r", putsOn(id("lb_A")))},
			map[string]string{"lb_A": you}, "", false},
		"takes off a rule's": {[]func(rows.Item) rows.Item{put("lb_A", "r0"), put("lb_B", "r0"), put("flagged", "r0")},
			[]rules.Rule{joining("r", takesOff(id("lb_A")), takesOff(id("flagged")))}, map[string]string{"lb_B": "r0"}, "", false},
		"a rule that takes off a deleted one does nothing": {[]func(rows.Item) rows.Item{put("lb_D", "r0")}, []rules.Rule{joining("r", takesOff(id("lb_D"))), joining("r2")},
			map[string]string{"lb_D": "r0"}, "", false},
		"not one that a person put on": {[]func(rows.Item) rows.Item{put("lb_A", you)}, []rules.Rule{joining("r", takesOff(id("lb_A")))},
			map[string]string{"lb_A": you}, "", false},
		"not one that a person took off": {[]func(rows.Item) rows.Item{takeOff("lb_A"), takeOff("flagged")},
			[]rules.Rule{joining("r", putsOn(id("lb_A")), putsOn(id("flagged")), putsOn(id("lb_B")))}, map[string]string{"lb_B": "r"}, "somebody took it off", false},
		"one that a person put on again and a rule took off": {
			[]func(rows.Item) rows.Item{takeOff("lb_A"), put("lb_A", you), func(thread rows.Item) rows.Item { return lists.TakeOff(thread, "lb_A", "r0") }},
			[]rules.Rule{joining("r", putsOn(id("lb_A")))}, map[string]string{"lb_A": "r"}, "", false},
		"the first rule decides, for each label": {[]func(rows.Item) rows.Item{put("lb_A", "r0")}, []rules.Rule{
			joining("r1", takesOff(id("lb_A")), putsOn(id("lb_B"))), joining("r2", putsOn(id("lb_A")), takesOff(id("lb_B")), putsOn(id("flagged"))),
		}, map[string]string{"lb_B": "r1", "flagged": "r2"}, "", false},
		"taking off what isn't on decides too":       {nil, []rules.Rule{joining("r1", takesOff(id("lb_A"))), joining("r2", putsOn(id("lb_A")))}, nil, "", false},
		"nor does one with a label that isn't there": {nil, []rules.Rule{joining("r", putsOn(id("lb_gone")), putsOn(id("lb_B"))), joining("r2", putsOn(id("flagged")))}, map[string]string{"flagged": "r2"}, "", false},
		"nor an ID of something else":                {nil, []rules.Rule{joining("r", putsOn(id("META")), putsOn(id("lb_B")))}, map[string]string{"lb_B": "r"}, "no such label", false},
		"nor one that puts on a deleted one":         {nil, []rules.Rule{joining("r", putsOn(id("lb_D")), putsOn(id("lb_B"))), joining("r2", putsOn(id("flagged")))}, map[string]string{"flagged": "r2"}, "", false},
		"no place, and none that only core puts on": {nil, []rules.Rule{joining("r",
			putsOn(id("archive")), putsOn(id("unread")), takesOff(id("inbox")), takesOff(id("all")), putsOn(id("lb_B")))},
			map[string]string{"lb_B": "r"}, "only core", false},
		"another thread": {nil, []rules.Rule{joining("r",
			rules.Step{Do: "labelThread", Args: map[string]any{"thread": id("other"), "label": id("lb_A")}}, putsOn(id("lb_B")))}, map[string]string{"lb_B": "r"}, "", false},
		"text is no label": {nil, []rules.Rule{joining("r", putsOn(id("lb_B")), putsOn("lb_A"), putsOn(id("flagged")))}, map[string]string{"lb_B": "r"}, "unknown", false},
		"a missing label":  {nil, []rules.Rule{joining("r", putsOn(ref("message.gone")), putsOn(id("lb_B")))}, map[string]string{"lb_B": "r"}, "", false},
		"a thread that the message puts in spam": {[]func(rows.Item) rows.Item{put("lb_A", "r0")}, []rules.Rule{joining("r",
			putsOn(id("lb_B")), takesOff(id("lb_A")), rules.Step{Do: "moveThread", Args: map[string]any{"thread": ref("joinThread.thread"), "place": id("spam")}})},
			map[string]string{"lb_A": "r0"}, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			for _, name := range []string{"A", "B", "D"} {
				row := rows.LabelKey("a1", "lb_"+name)
				row["name"], row[rows.Rev] = rows.Text(name), rows.Text("r")
				if name == "D" {
					row["deleted"] = rows.Number(1)
				}
				w.put(row)
			}
			_, first := w.stores(said(t, 0, "ana"))
			row := w.rowOf(first.ThreadID)
			for _, change := range c.was {
				row = change(row)
			}
			w.put(row)
			w.has(c.rules...)
			log := logged(t)
			_, got := w.stores(said(t, 1, "ben"))
			if got.ThreadID != first.ThreadID {
				t.Fatal("it is in another thread")
			}
			w.hasLabels(got.ThreadID, c.want)
			// One line is always there: that the message was stored.
			if (c.skips == "") != (strings.Count(log.String(), "\n") == 1) || !strings.Contains(log.String(), c.skips) || strings.Contains(log.String(), "Title") {
				t.Errorf("the log is %q", log)
			}
			if spam := lists.Place(w.rowOf(got.ThreadID)) == "spam"; spam != c.inSpam {
				t.Errorf("whether it is in spam is %t", spam)
			}
		})
	}
}

// A rule before the message is in a thread has none to label.
func TestALabelAboveTheJoin(t *testing.T) {
	w := newWorld(t)
	w.has(rules.Rule{ID: "r", Steps: []rules.Step{
		{Do: "labelThread", Args: map[string]any{"thread": id(""), "label": id("flagged")}},
		{Do: "labelThread", Args: map[string]any{"thread": id("new"), "label": id("flagged")}},
	}})
	_, got := w.stores(said(t, 0, "ana"))
	w.hasLabels(got.ThreadID, nil)
}

// The rules below see what those above did, though it isn't saved yet.
func TestARuleSeesTheLabelsOfThoseAbove(t *testing.T) {
	w := newWorld(t)
	thread := map[string]any{"thread": ref("joinThread.thread")}
	w.has(joining("r1", putsOn(id("flagged"))), joining("r2",
		rules.Step{Run: "thread", Args: thread},
		rules.Step{If: []any{"thread.labels", "contains", []any{id("flagged")}}},
		rules.Step{Do: "moveThread", Args: map[string]any{"thread": ref("joinThread.thread"), "place": id("archive")}},
	))
	_, got := w.stores(said(t, 0, "ana"))
	if place := lists.Place(w.rowOf(got.ThreadID)); place != "archive" {
		t.Errorf("it is in %s", place)
	}
}

// A thread can't have more than nine, and those that a rule takes off for the same message still count.
func TestTheMostLabelsByRules(t *testing.T) {
	w := newWorld(t)
	ids := w.makes(10)
	steps := []rules.Step{putsOn(id("flagged"))}
	for _, one := range ids {
		steps = append(steps, putsOn(id(one)))
	}
	w.has(joining("r", steps...))
	log := logged(t)
	_, got := w.stores(said(t, 0, "ana"))
	want := map[string]string{"flagged": "r"}
	for _, one := range ids[:9] {
		want[one] = "r"
	}
	w.hasLabels(got.ThreadID, want)
	if !strings.Contains(log.String(), "too many") || !strings.Contains(log.String(), ids[9]) {
		t.Errorf("the log is %q", log)
	}
	w.has(joining("r", takesOff(id(ids[0])), putsOn(id(ids[9]))))
	had := len(w.table.Requests())
	next := said(t, 1, "ana")
	next.envelope.SortAt = next.envelope.SortAt.Add(40 * 24 * time.Hour) // in another month, for the most rows
	w.stores(next)
	delete(want, ids[0])
	w.hasLabels(got.ThreadID, want)
	if n := mostRows(w.table.Requests()[had:]); n > 59 { // 4 for each list, one for the rules and one for the vectors, as "Commits" in DATA-MODEL.md says
		t.Errorf("the biggest transaction has %d rows", n)
	}

	// The next message finds the room.
	w.stores(said(t, 2, "ana"))
	want[ids[9]] = "r"
	w.hasLabels(got.ThreadID, want)
}

func mostRows(requests []dynamotest.Request) (most int) {
	for _, r := range requests {
		if items, ok := r.Body["TransactItems"].([]any); ok {
			most = max(most, len(items))
		}
	}
	return most
}

// A label is deleted while the message is being stored. The attempt fails, and in the next one the rule that names it does nothing.
func TestALabelThatGoesWhileARuleUsesIt(t *testing.T) {
	w := newWorld(t)
	label := w.makes(1)[0]
	w.has(joining("r", putsOn(id(label))), joining("r2", putsOn(id("flagged"))))
	armed, table := false, w.table
	w.aws = awstest.New(t, signedBy(t, "made-up", dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if armed && r.Operation == "TransactWriteItems" {
			armed = false
			w.must(w.changer().Delete(t.Context(), label))
		}
		return table.Answer(r)
	})), byUse(t, w.bucket))
	w.intake = intake(w.aws.Config())
	m := said(t, 0, "ana")
	w.upload(m)
	armed = true
	got := w.commit(m)
	w.hasLabels(got.ThreadID, map[string]string{"flagged": "r2"})
}

// If the rules crash, the message is in a new thread with none.
func TestNoLabelsAfterACrash(t *testing.T) {
	w := newWorld(t)
	w.has(joining("r", putsOn(id("flagged"))))
	after(t)
	_, got := w.stores(said(t, 0, "ana")) // core's own rules did nothing, so there is no place
	w.hasLabels(got.ThreadID, nil)
}

// Somebody moves a thread with mail that they hadn't seen. Only its place is decided again.
func TestAMoveLabelsNothing(t *testing.T) {
	w := newWorld(t)
	row, got := w.stores(said(t, 0, "ana"))
	w.has(rules.Rule{ID: "r", Steps: []rules.Step{
		{Do: "labelThread", Args: map[string]any{"thread": id(got.ThreadID), "label": id("flagged")}},
		{Do: "moveThread", Args: map[string]any{"thread": id(got.ThreadID), "place": id("now")}},
	}})
	after := w.again(got.ThreadID, "archive", needed(row))
	if len(by(after)) != 0 || lists.Place(after) != "now" {
		t.Errorf("the labels are %v, in %s", by(after), lists.Place(after))
	}
}
