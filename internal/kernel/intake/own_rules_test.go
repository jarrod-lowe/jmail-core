package intake

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	registered "github.com/jarrod-lowe/jmail-core/internal/kernel/modules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
)

func (w *world) ruleChanger() *ownrules.Changer {
	return ownrules.NewChanger(dynamodb.NewFromConfig(w.aws.Config()), "main", "a1", "u1", commit.Nobody)
}

// aboveAnswers adds a rule just below the one that joins, for mail that is surely from this person.
func (w *world) aboveAnswers(name, from string, then ...ownrules.Step) {
	w.Helper()
	_, err := w.ruleChanger().Create(w.Context(), name, ownrules.Rule{ID: name, When: ownrules.Arrives, Name: name, Steps: forMailFrom(from, then...)},
		ownrules.Position{Before: "answers"})
	w.must(err)
}

// forMailFrom is the steps of a rule for mail that is surely from somebody.
func forMailFrom(person string, then ...ownrules.Step) []ownrules.Step {
	return append([]ownrules.Step{
		{Run: "message", Args: map[string]any{"message": ref("trigger.message")}},
		{Run: "thread", Args: map[string]any{"thread": ref("message.thread")}},
		{If: []any{"message.from", "is", []any{person + "@madeup.example"}}},
	}, then...)
}

func moves(place string) ownrules.Step {
	return ownrules.Step{Do: "moveThread", Args: map[string]any{"thread": ref("message.thread"), "place": id(place)}}
}

// kinds is what each kind of value in a rule is, as a module gives it.
var kinds = map[manifest.Kind]func(any) bool{
	manifest.Thread: isA[rules.ID], manifest.Place: isA[rules.ID], manifest.Moment: isA[time.Time],
	manifest.Text: isA[string], manifest.Choice: isA[string], manifest.Number: isA[float64], manifest.YesNo: isA[bool],
	manifest.About:  isA[contract.About],
	manifest.Labels: isListOf[rules.ID], manifest.Texts: isListOf[string],
}

func isA[T any](value any) bool {
	_, ok := value.(T)
	return ok
}

func isListOf[T any](value any) bool {
	list, ok := value.([]any)
	return ok && len(list) > 0 && !slices.ContainsFunc(list, func(one any) bool { return !isA[T](one) })
}

// What a rule may use when it is saved is what there is when it runs: the modules give what their manifests say.
func TestTheChecksKnowWhatThereIs(t *testing.T) {
	same := func(what string, known, there []string) {
		t.Helper()
		slices.Sort(known)
		slices.Sort(there)
		if !slices.Equal(known, there) {
			t.Errorf("the %s are %q, and the checks know %q", what, there, known)
		}
	}
	known := map[string]ownrules.Does{}
	for _, action := range ownrules.Actions {
		known[action.Name] = action
	}
	same("actions", slices.Collect(maps.Keys(known)), slices.Collect(maps.Keys(actions)))

	// Between them, these messages have every value.
	w := newWorld(t)
	given := map[string]*[]rules.Values{}
	for name := range modules {
		given[name] = gives(t, name)
	}
	looks := []rules.Step{
		{Run: "message", Args: map[string]any{"message": ref("trigger.message")}},
		{Run: "findThread", Args: map[string]any{"message": ref("trigger.message")}},
		{Run: "thread", Args: map[string]any{"thread": ref("findThread.thread")}},
		{Run: "timer", Args: map[string]any{"thread": ref("findThread.thread")}},
		{Run: "contacts", Args: map[string]any{"address": ref("message.from")}},
		{Run: "account"},
		{Run: "times", Args: map[string]any{"from": ref("trigger.now"), "timeZone": ref("account.timeZone")}},
	}
	w.has(append(starting(), rules.Rule{ID: "looks", Steps: looks})...)
	w.knows("ana@madeup.example", w.makes(1)...)
	first := said(t, 0, "ana")
	first.envelope.Participants[0].Domains = []string{"madeup.example"}
	first.envelope.Variables[contract.VariableAutomatic] = false
	_, got := w.stores(first)
	row := w.rowOf(got.ThreadID)
	fields(row["labels"])["flagged"] = fields(row["labels"])["inbox"]
	w.put(lists.WithTimer(row, &lists.Timer{At: now, By: lists.ByYou}))
	w.stores(said(t, 1, "ana"))
	w.movedTo(got.ThreadID, "spam")
	w.stores(said(t, 2, "ben"))
	w.stores(aBuild(t, 3))
	w.hasStored(ownrules.Of(rules.Rule{ID: "looks", When: ownrules.Saved, Steps: looks[:1]}))
	w.save(Writing{Key: "k", User: "u1", WantedThread: got.ThreadID, Text: "Made up"})

	for _, m := range registered.All {
		name, all := m.Module, given[m.Module]
		says := map[string]manifest.Type{}
		for _, v := range m.Variables {
			says[v.Key] = v.Type
		}
		seen := rules.Values{}
		for _, values := range *all {
			for value, v := range values {
				if list, ok := v.([]any); v != nil && !(ok && len(list) == 0) {
					seen[value] = v
				}
			}
		}
		same("values of "+name, slices.Collect(maps.Keys(says)), slices.Collect(maps.Keys(seen)))
		for value, v := range seen {
			if is := kinds[says[value].Kind]; is == nil || !is(v) {
				t.Errorf("%s.%s is %T, and its manifest has it as %s", name, value, v, says[value].Kind)
			}
			if text, _ := v.(string); says[value].Kind == manifest.Choice && !slices.Contains(says[value].Values, text) {
				t.Errorf("%s.%s is none of its choices", name, value)
			}
		}
	}
	joined, err := (&placing{thread: "a"}).join(t.Context(), "", rules.Values{})
	w.must(err)
	var joins []string
	for _, v := range known["joinThread"].Gives {
		joins = append(joins, v.Key)
	}
	same("values of joinThread", joins, slices.Collect(maps.Keys(joined)))
}

// "A rule that archives" in the checks of architecture/README.md. The part about an offline move is in the package modify.
func TestARuleThatArchives(t *testing.T) {
	unlessItWaits := ownrules.Step{If: []any{"thread.place", "isNot", []any{id("inbox"), id("now"), id("listen"), id("desk"), id("think"), id("day")}}}
	for name, c := range map[string]struct {
		then  []ownrules.Step
		place string // where a thread from the inbox ends up
	}{
		"it looks first": {[]ownrules.Step{unlessItWaits, moves("archive")}, "inbox"}, "it doesn't": {[]ownrules.Step{moves("archive")}, "archive"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.aboveAnswers("mine", "ana", c.then...)
			row, started := w.stores(said(t, 0, "ben"))
			decided(t, row, "join", "core")
			row, got := w.stores(said(t, 1, "ana"))
			if got.ThreadID != started.ThreadID {
				t.Fatal("it is in another thread")
			}
			if c.place == "inbox" {
				decided(t, row, "join", "")
				w.isIn(got.ThreadID, "inbox", "core", "")
			} else {
				decided(t, row, "join", "mine")
				w.isIn(got.ThreadID, "archive", "mine", "inbox")
			}
			w.movedTo(got.ThreadID, "archive")
			w.stores(said(t, 2, "ana"))
			if place := w.rowOf(got.ThreadID); fields(place["labels"])["archive"] == nil {
				t.Error("one that is filed already isn't left there")
			}
			row, _ = w.stores(said(t, 3, "ben")) // which it doesn't match
			decided(t, row, "join", "back-again")
			w.isIn(got.ThreadID, "inbox", "back-again", "archive")
		})
	}

	w := newWorld(t)
	w.aboveAnswers("mine", "ana", unlessItWaits, moves("archive"))
	row, got := w.stores(said(t, 0, "ana"))
	decided(t, row, "join", "mine")
	w.isIn(got.ThreadID, "archive", "mine", "")
}

// What there is so far of "A rule that trashes" there.
func TestARuleThatTrashes(t *testing.T) {
	for _, place := range labels.Places() {
		if place.ID == labels.Trash || place.ID == labels.Spam { // no mail from her joins one in spam that ben has written in
			continue
		}
		w := newWorld(t)
		w.aboveAnswers("mine", "ana", moves("trash"))
		_, started := w.stores(said(t, 0, "ben"))
		w.movedTo(started.ThreadID, place.ID)
		row, _ := w.stores(said(t, 1, "ana"))
		decided(t, row, "join", "mine")
		w.isIn(started.ThreadID, "trash", "mine", place.ID)
	}
}

// "Rules that disagree" there.
func TestRulesThatDisagree(t *testing.T) {
	w := newWorld(t)
	labels := w.makes(2)
	putsOn := func(label string) ownrules.Step {
		return ownrules.Step{Do: "labelThread", Args: map[string]any{"thread": ref("message.thread"), "label": id(label)}}
	}
	w.aboveAnswers("first", "ana", moves("desk"), putsOn(labels[0]))
	w.aboveAnswers("second", "ana", moves("think"), putsOn(labels[1]))
	stores := func(n int) (place, by string) {
		t.Helper()
		m := said(t, n, "ana")
		m.envelope.Threading.Joins = nil
		row, got := w.stores(m)
		thread := w.rowOf(got.ThreadID)
		w.hasLabels(got.ThreadID, map[string]string{labels[0]: "first", labels[1]: "second"})
		place = lists.Place(thread)
		by = text(fields(fields(thread["labels"])[place])["by"])
		if by != text(row[placeBy]) {
			t.Errorf("its thread was moved by %s, and the message says %s", by, text(row[placeBy]))
		}
		return place, by
	}
	if place, by := stores(0); place != "desk" || by != "first" {
		t.Errorf("it is in %s by %s", place, by)
	}
	_, err := w.ruleChanger().Change(t.Context(), "second", ownrules.Change{Position: &ownrules.Position{Before: "first"}})
	w.must(err)
	if place, by := stores(1); place != "think" || by != "second" {
		t.Errorf("with the order changed, it is in %s by %s", place, by)
	}

	changed := make(chan error, 1)
	go func() {
		var err error
		for n := 0; n < 30 && err == nil; n++ {
			beside := ownrules.Position{Before: "first"}
			if n%2 == 0 {
				beside = ownrules.Position{After: "first"}
			}
			_, err = w.ruleChanger().Change(t.Context(), "second", ownrules.Change{Position: &beside})
		}
		changed <- err
	}()
	for n := range 20 {
		if place, by := stores(n + 2); place+by != "deskfirst" && place+by != "thinksecond" {
			t.Errorf("while the order changes, it is in %s by %s", place, by)
		}
	}
	w.must(<-changed)
}

// A message goes by a rule as it was before a change, or as it is after it, and never by some of each.
func TestARuleThatChangesWhileMessagesArrive(t *testing.T) {
	w := newWorld(t)
	either := func(place string, read bool) []ownrules.Step {
		return forMailFrom("ana", moves(place), ownrules.Step{Do: "setMessage", Args: map[string]any{"message": ref("trigger.message"), "read": read}})
	}
	w.aboveAnswers("mine", "ana", moves("archive"), either("archive", true)[4])
	changed := make(chan error, 1)
	go func() {
		var err error
		for n := 0; n < 30 && err == nil; n++ {
			with := ownrules.Change{Steps: either("desk", false)}
			if n%2 == 0 {
				with.Steps = either("archive", true)
			}
			_, err = w.ruleChanger().Change(t.Context(), "mine", with)
		}
		changed <- err
	}()
	for n := range 20 {
		m := said(t, n, "ana")
		m.envelope.Threading.Joins = nil
		_, got := w.stores(m)
		on := fields(w.rowOf(got.ThreadID)["labels"])
		if (on["archive"] == nil) == (on["desk"] == nil) {
			t.Fatalf("message %d is in %v", n, on)
		}
		w.isRead(got, on["archive"] != nil, on["archive"] != nil)
	}
	w.must(<-changed)
}

// An account can be without any of the starting rules. Core's own still give each message a thread, and that a place.
func TestTheStartingRulesAreGone(t *testing.T) {
	w := newWorld(t)
	for _, r := range starting() {
		_, err := w.ruleChanger().Delete(t.Context(), r.ID)
		w.must(err)
	}
	row, first := w.stores(said(t, 0, "ana"))
	decided(t, row, "core", "core")
	row, second := w.stores(said(t, 1, "ben"))
	decided(t, row, "core", "core")
	if first.ThreadID == second.ThreadID {
		t.Error("something joined them")
	}
	w.isIn(second.ThreadID, "inbox", "core", "")
}

// The done-when of step 6.14: a rule for GitHub's pipeline emails labels those, and no others from GitHub.
func TestARuleThatLabelsPipelineEmails(t *testing.T) {
	w := newWorld(t)
	label := w.makes(1)[0]
	w.aboveAnswers("pipelines", "github",
		ownrules.Step{If: []any{"message.subject", "startsWith", []any{"Run failed:", "Run cancelled:"}}},
		ownrules.Step{Do: "labelThread", Args: map[string]any{"thread": ref("message.thread"), "label": id(label)}},
	)
	for n, c := range []struct {
		from, title string
		sure        contract.Verified
		labelled    bool
	}{
		{"github", "Run failed: made up", contract.VerifiedYes, true},
		{"github", "run cancelled: made up", contract.VerifiedYes, true},
		{"github", "A pull request that says Run failed: too", contract.VerifiedYes, false},
		{"ana", "Run failed: made up", contract.VerifiedYes, false},
		{"github", "Run failed: made up", contract.VerifiedNo, false}, // somebody forged it
	} {
		m := said(t, n, c.from)
		m.envelope.Title, m.envelope.SenderVerified, m.envelope.Threading.Joins = c.title, c.sure, nil
		_, got := w.stores(m)
		want := map[string]string{}
		if c.labelled {
			want[label] = "pipelines"
		}
		w.hasLabels(got.ThreadID, want)
	}

	// With the label deleted, the rule does nothing, and once it is back the rule goes on.
	stores := func(n int) string {
		m := said(t, n, "github")
		m.envelope.Title, m.envelope.Threading.Joins = "Run failed: made up", nil
		_, got := w.stores(m)
		return got.ThreadID
	}
	w.must(w.changer().Delete(t.Context(), label))
	w.hasLabels(stores(10), map[string]string{})
	_, err := w.changer().Restore(t.Context(), label, "")
	w.must(err)
	w.hasLabels(stores(11), map[string]string{label: "pipelines"})
}
