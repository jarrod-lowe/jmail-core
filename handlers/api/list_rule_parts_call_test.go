package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
)

// askRuleParts makes a request with this If-None-Match, if that isn't empty.
func askRuleParts(t *testing.T, caller *member, language, has string) apitest.Reply {
	t.Helper()
	headers := map[string]string{}
	if has != "" {
		headers["if-none-match"] = has
	}
	reply := sendHeaders(t, caller, getRuleParts, nil, "lang="+language, "", claims(), headers)
	apitest.Check(t, "listRuleParts", reply)
	return reply
}

func partsIn(t *testing.T, language string) calls.RuleParts {
	t.Helper()
	reply := askRuleParts(t, &member{t: t}, language, "")
	var got calls.RuleParts
	if err := json.Unmarshal([]byte(reply.Body), &got); reply.Status != http.StatusOK || err != nil {
		t.Fatalf("the reply is %d: %v", reply.Status, err)
	}
	if reply.CacheControl != "private, no-cache" || reply.ETag != `"`+string(got.Version)+`"` {
		t.Errorf("the headers are %q and %q, for the version %s", reply.CacheControl, reply.ETag, got.Version)
	}
	return got
}

// Core has the names only in English, which any other language gets.
func TestRuleParts(t *testing.T) {
	english := partsIn(t, "en")
	for _, language := range []string{"mi", "EN-nz"} {
		other := partsIn(t, language)
		if other.Lang != language {
			t.Errorf("lang is %q, not %q as it was asked", other.Lang, language)
		}
		other.Lang = english.Lang
		if a, b := asJSON(t, other), asJSON(t, english); a != b {
			t.Errorf("%s doesn't get the English names", language)
		}
	}
	if body := asJSON(t, english); strings.Contains(body, `:""`) || strings.Contains(body, `null`) {
		t.Error("something has no name, or isn't there")
	}
	i := slices.IndexFunc(english.Modules, func(m calls.RulePart) bool { return m.Id == "message" })
	j := slices.IndexFunc(english.Modules[i].Gives, func(v calls.RuleValue) bool { return v.Key == "claimedFrom" })
	if got := english.Modules[i].Gives[j]; got.Name != "claimed from" || got.Kind != "text" || got.About == "" {
		t.Errorf("message.claimedFrom is %+v", got)
	}
	place := english.Kinds[slices.IndexFunc(english.Kinds, func(k calls.RuleKind) bool { return k.Kind == "place" })]
	if got := place.Written.Ids[0]; got.Id != "inbox" || got.Name != "Sweep" {
		t.Errorf("the first place is %+v, and not as core's own words have it", got)
	}
}

func asJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRulePartsThatTheClientHas(t *testing.T) {
	caller := &member{t: t}
	tag := askRuleParts(t, caller, "en", "").ETag
	for has, want := range map[string]int{
		tag: http.StatusNotModified, "W/" + tag: http.StatusNotModified, `"other", ` + tag: http.StatusNotModified, "*": http.StatusNotModified,
		`"ba7816bf8f01cfea"`: http.StatusOK, strings.Trim(tag, `"`): http.StatusOK, `"*"`: http.StatusOK,
	} {
		reply := askRuleParts(t, caller, "en", has)
		if reply.Status != want || reply.ETag != tag || reply.CacheControl != "private, no-cache" || (reply.Body == "") != (want == http.StatusNotModified) {
			t.Errorf("with %s the reply is %d, with the headers %q and %q and %d bytes", has, reply.Status, reply.ETag, reply.CacheControl, len(reply.Body))
		}
	}
}

func TestRulePartsHaveTheVersionThatStartupGives(t *testing.T) {
	var startup calls.Startup
	caller := &member{t: t, accounts: []string{"a1"}, types: twoTypes(t)}
	if err := json.Unmarshal([]byte(send(t, caller, getStartup, claims()).Body), &startup); err != nil {
		t.Fatal(err)
	}
	if got := partsIn(t, "en").Version; got == "" || got != startup.RuleParts.Version {
		t.Errorf("the version is %q, and %q in startup", got, startup.RuleParts.Version)
	}
}

func TestTheVersionOfRulePartsChangesWithAName(t *testing.T) {
	h := newHandler(t)
	version := func() calls.RulePartsStamp {
		t.Helper()
		v, err := h.rulePartsVersion()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	was := version()
	h.core["mi"] = map[string]string{"error.notFound": "a"}
	unused := version()
	h.core["mi"]["label.trash"] = "b"
	if named := version(); named == was || named == unused {
		t.Error("the name of a place in another language leaves the version as it was")
	}
	for range 20 { // the order of a map differs
		if version() == was {
			t.Fatal("the version isn't the same each time")
		}
	}
}

func TestRulePartsOfNoLanguage(t *testing.T) {
	for _, query := range []string{"", "lang=", "lang=en_NZ", "language=en"} {
		reply := sendWith(t, &member{t: t}, getRuleParts, query, claims())
		if reply.Status != http.StatusBadRequest {
			t.Errorf("the status for %q is %d, not 400", query, reply.Status)
		}
	}
}

// editor makes rules from nothing but the reply, as a client would.
type editor struct {
	calls.RuleParts
	has map[string]calls.RuleValue // what the steps so far give, by reference
}

func (e *editor) kind(name calls.RuleKindName) calls.RuleKind {
	return e.Kinds[slices.IndexFunc(e.Kinds, func(k calls.RuleKind) bool { return k.Kind == name })]
}

// offers are all the values that can be put where this kind is wanted.
func (e *editor) offers(name calls.RuleKindName, choices calls.RuleChoices) []any {
	var all []any
	kind := e.kind(name)
	if w := kind.Written; w != nil {
		switch w.As {
		case "text":
			all = append(all, strings.Repeat("a", int(e.Limits.Text)))
		case "number":
			all = append(all, 2)
		case "yesNo":
			all = append(all, true, false)
		case "choice":
			for _, c := range choices {
				all = append(all, c.Value)
			}
		}
		for _, id := range w.Ids {
			all = append(all, map[string]string{"id": id.Id})
		}
		if w.Of != nil {
			all = append(all, map[string]string{"id": map[string]string{"thread": madeUpThread, "label": travel}[*w.Of]})
		}
	}
	for ref, value := range e.has {
		fits := slices.Contains(kind.Refs, value.Kind) &&
			!slices.ContainsFunc(value.Values, func(c calls.RuleChoice) bool { return !slices.Contains(choices, c) })
		if fits {
			all = append(all, map[string]string{"ref": ref})
		}
	}
	return all
}

func (e *editor) gives(from string, values []calls.RuleValue) {
	for _, v := range values {
		e.has[from+"."+v.Key] = v
	}
}

// When a time comes there is only a thread, so there is less to use, and a place can be the one that the thread is to go to.
func TestRulePartsForWhenTimeComes(t *testing.T) {
	parts := partsIn(t, "en")
	event := parts.Events[slices.IndexFunc(parts.Events, func(e calls.RuleEvent) bool { return e.Id == "time.comes" })]
	if event.Name == "" || event.About == "" || len(event.Gives) != 1 || event.Gives[0].Key != "thread" || event.Gives[0].Kind != "thread" {
		t.Errorf("the event is %+v", event)
	}
	if got := fmt.Sprint(event.Modules, event.Actions); got != "[thread] [moveThread labelThread unlabelThread setThread]" {
		t.Errorf("its rules can use %s", got)
	}
	thread := parts.Modules[slices.IndexFunc(parts.Modules, func(m calls.RulePart) bool { return m.Id == "thread" })]
	next := thread.Gives[slices.IndexFunc(thread.Gives, func(v calls.RuleValue) bool { return v.Key == "next" })]
	if moved := parts.Events[slices.IndexFunc(parts.Events, func(e calls.RuleEvent) bool { return e.Id == "thread.moved" })]; len(moved.Gives) != 2 ||
		moved.Gives[1].Key != "movedBy" || moved.Gives[1].Kind != "text" || fmt.Sprint(moved.Modules, moved.Actions) != fmt.Sprint(event.Modules, event.Actions) {
		t.Errorf("when a thread moves, the event is %+v", moved)
	}
	if next.Kind != "placeToMoveTo" || next.Name == "" || next.About == "" {
		t.Errorf("thread.next is %+v", next)
	}
}

// Each thing that the reply offers for an event can be saved in a rule.
func TestWhatIsOfferedCanBeSaved(t *testing.T) {
	for i, least := range []int{100, 20, 20} {
		event := partsIn(t, "en").Events[i]
		t.Run(string(event.Id), func(t *testing.T) { canBeSaved(t, event, least) })
	}
}

// canBeSaved tries all that is offered for this event, which is at least so many steps.
func canBeSaved(t *testing.T, event calls.RuleEvent, least int) {
	t.Helper()
	w := threadstest.New(t, "a1")
	parts := partsIn(t, "en")
	notFor := func(ids []string) func(calls.RulePart) bool {
		return func(p calls.RulePart) bool { return !slices.Contains(ids, p.Id) }
	}
	parts.Modules = slices.DeleteFunc(parts.Modules, notFor(event.Modules))
	parts.Actions = slices.DeleteFunc(parts.Actions, notFor(event.Actions))
	e := &editor{parts, map[string]calls.RuleValue{}}
	e.gives(e.Trigger.Id, event.Gives)
	step := func(form string, part calls.RulePart, argument string, value any) map[string]any {
		args := map[string]any{}
		for _, a := range part.Takes {
			if a.Needed {
				args[a.Key] = e.offers(a.Kind, a.Values)[0]
			}
		}
		if argument != "" {
			args[argument] = value
		}
		return map[string]any{form: part.Id, "args": args}
	}
	var above, tries []map[string]any
	for _, m := range e.Modules {
		above = append(above, step("run", m, "", nil))
		e.gives(m.Id, m.Gives)
	}
	for form, all := range map[string][]calls.RulePart{"run": e.Modules, "do": e.Actions} {
		for _, part := range all {
			for _, a := range part.Takes {
				offers := e.offers(a.Kind, a.Values)
				if len(offers) == 0 {
					t.Errorf("nothing can be given to %s as %s", part.Id, a.Key)
				}
				for _, value := range offers {
					try := step(form, part, a.Key, value)
					args := try["args"].(map[string]any)
					if part.NeedsAny && a.Needed {
						args["read"] = true
					}
					tries = append(tries, try)
				}
			}
		}
	}
	for ref, v := range e.has {
		kind := e.kind(v.Kind)
		if kind.ListOf != nil {
			v.Kind = *kind.ListOf
		}
		for _, how := range kind.Compare {
			c := e.Comparisons[slices.IndexFunc(e.Comparisons, func(c calls.RuleComparison) bool { return c.Id == how })]
			if !c.TakesValues {
				tries = append(tries, map[string]any{"if": []any{ref, how}})
				continue
			}
			for values := range slices.Chunk(e.offers(v.Kind, v.Values), int(e.Limits.Values)) {
				tries = append(tries, map[string]any{"if": []any{ref, how, values}})
			}
		}
	}
	save := func(n int, steps []map[string]any) apitest.Reply {
		body := asJSON(t, map[string]any{"id": fmt.Sprintf("r%d", n), "when": event.Id, "name": "Mine", "position": map[string]any{"at": "last"}, "steps": steps})
		return ruleCall(t, w, postRule, "", fmt.Sprintf("k%d", n), body)
	}
	room := int(e.Limits.Steps) - len(above)
	n := 0
	for some := range slices.Chunk(tries, min(room, 10)) { // few enough to stay under the limit of bytes
		n++
		if reply := save(n, slices.Concat(above, some)); reply.Status != http.StatusOK {
			t.Errorf("the steps %s give %d %s", asJSON(t, some), reply.Status, reply.Body)
		}
	}
	if len(tries) < least {
		t.Errorf("only %d steps were tried", len(tries))
	}
	stops := slices.Repeat([]map[string]any{{"stop": true}}, int(e.Limits.Steps)+1)
	if most, more := save(998, stops[1:]), save(999, stops); most.Status != http.StatusOK || more.Status != http.StatusBadRequest {
		t.Errorf("as many steps as can be give %d, and one more %d", most.Status, more.Status)
	}
}

func BenchmarkRuleParts(b *testing.B) {
	h := newHandler(b)
	b.Run("version", func(b *testing.B) {
		for b.Loop() {
			if _, err := h.rulePartsVersion(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("parts", func(b *testing.B) {
		for b.Loop() {
			if _, err := h.ruleParts("en"); err != nil {
				b.Fatal(err)
			}
		}
	})
}
