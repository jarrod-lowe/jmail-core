package intake

import (
	"bytes"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// asks is a rule that runs the module of this type, and then moves the message's thread if this holds.
func asks(kind string, condition ...any) rules.Rule {
	message := map[string]any{"message": ref("trigger.message")}
	return rules.Rule{ID: "asks", Steps: []rules.Step{
		{Run: kind, Args: message}, {If: condition}, {Run: "message", Args: message},
		{Do: "moveThread", Args: map[string]any{"thread": ref("message.thread"), "place": id("archive")}},
	}}
}

// A rule gets a type's own variables of a message when it comes, and the same when a move runs the rules again.
func TestARuleReadsATypesVariables(t *testing.T) {
	join := starting()[slices.IndexFunc(starting(), func(r rules.Rule) bool { return r.ID == "join" })]
	for name, c := range map[string]struct {
		rule  rules.Rule
		holds bool
	}{
		"a choice":         {asks("madeup", "madeup.scan", "is", []any{"unsure", "unchecked"}), true},
		"another choice":   {asks("madeup", "madeup.scan", "is", []any{"clean"}), false},
		"a text":           {asks("madeup", "madeup.list", "endsWith", []any{".example"}), true},
		"a number":         {asks("madeup", "madeup.size", "atLeast", []any{1.5}), true},
		"a bigger number":  {asks("madeup", "madeup.size", "atLeast", []any{2.0}), false},
		"yes or no":        {asks("madeup", "madeup.isUrgent", "is", []any{false}), true},
		"one of core's":    {asks("madeup", "madeup.suspect", "exists"), false},
		"of another type":  {asks("other", "other.scan", "exists"), false},
		"missing of other": {asks("other", "other.scan", "missing"), true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.has(join, c.rule)
			m := said(t, 0, "ana")
			m.envelope.Variables = map[string]any{"suspect": false, "scan": "unsure", "list": "lunch.madeup.example", "size": 1.5, "isUrgent": false}
			row, got := w.stores(m)
			place := "inbox"
			if c.holds {
				place = "archive"
			}
			if in := lists.Place(w.rowOf(got.ThreadID)); in != place {
				t.Errorf("when it comes, it goes to %s, not %s", in, place)
			}
			if in := lists.Place(w.again(got.ThreadID, "inbox", needed(row))); in != place {
				t.Errorf("at a move, it goes to %s, not %s", in, place)
			}
		})
	}
}

// What the manifest doesn't say of a variable isn't kept, and the message is. The log has the names, and no value.
func TestVariablesThatTheManifestHasNot(t *testing.T) {
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(was)
	w := newWorld(t)
	m := said(t, 0, "ana")
	sent := map[string]any{
		"suspect": false, "automatic": true, "list": "a", "isUrgent": "SECRET", "scan": "SECRET", "other": "SECRET", "size": true, "huge": 1e200,
	}
	m.envelope.Variables = sent
	row, _ := w.stores(m)
	want := rows.Item{"variables": attribute(map[string]any{"suspect": false, "automatic": true, "list": "a"})}
	same(t, "what is kept", rows.Item{"variables": row["variables"]}, want)
	if !strings.Contains(log.String(), `variables="[huge isUrgent other scan size]"`) || strings.Contains(log.String(), "SECRET") {
		t.Errorf("the log has %s", log.String())
	}
	if len(sent) != 8 {
		t.Error("the caller's own were changed")
	}
}

// An account's own rule puts an email in spam if it couldn't be checked, or if the check couldn't tell. No starting rule does.
func TestAnOwnRuleForDoubtfulMail(t *testing.T) {
	email := madeUpType
	email.Type = "email"
	message := map[string]any{"message": ref("trigger.message")}
	for name, c := range map[string]struct {
		scan     any
		on, spam bool
	}{
		"no such rule": {"unsure", false, false}, "not sure": {"unsure", true, true}, "not checked": {"unchecked", true, true},
		"clean": {"clean", true, false}, "from before there was any": {nil, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			if c.on {
				changer := w.ruleChanger()
				changer.Types = []contract.Manifest{email}
				_, err := changer.Create(t.Context(), "k", ownrules.Rule{ID: "doubtful", When: ownrules.Arrives, Name: "Doubtful", Steps: []ownrules.Step{
					{Run: "email", Args: message}, {If: []any{"email.scan", "is", []any{"unsure", "unchecked"}}},
					{Do: "joinThread", Args: map[string]any{"message": ref("trigger.message"), "thread": id("new")}},
					{Do: "moveThread", Args: map[string]any{"thread": ref("joinThread.thread"), "place": id("spam")}},
					{Stop: true},
				}}, ownrules.Position{After: "suspect-mail"})
				w.must(err)
			}
			m := said(t, 0, "ana")
			if m.envelope.Variables = map[string]any{"suspect": false}; c.scan != nil {
				m.envelope.Variables["scan"] = c.scan
			}
			w.uploadOf("email", m)
			got, err := w.intake.Commit(t.Context(), w.heard, email, m.envelope)
			w.must(err)
			row := w.rows("M#" + got.MessageID)[0]
			if c.spam {
				decided(t, row, "doubtful", "doubtful")
				w.isIn(got.ThreadID, "spam", "doubtful", "")
			} else {
				decided(t, row, "join", "core")
			}
		})
	}
}

func TestAMessageWithNoVariables(t *testing.T) {
	if got := known(t.Context(), madeUpType, "m", nil); !reflect.DeepEqual(got, map[string]any{}) {
		t.Errorf("it has %v", got)
	}
}
