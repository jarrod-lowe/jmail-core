package ownrules

import (
	"encoding/json/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
)

const (
	asksMessage = `{"run":"message","args":{"message":{"ref":"trigger.message"}}}`
	asksThread  = `{"run":"thread","args":{"thread":{"ref":"message.thread"}}}`
	ifIncoming  = `{"if":["message.incoming","is",[true]]}`
	above       = asksMessage + `,` + asksThread + `,` + ifIncoming + `,` // so what comes after is step 3
)

func steps(t *testing.T, written string) (found []Step) {
	t.Helper()
	if err := json.Unmarshal([]byte("["+written+"]"), &found); err != nil {
		t.Fatal(err)
	}
	return found
}

func TestTheMistakesInSteps(t *testing.T) {
	own := map[string]ownlabels.Label{"lb_there": {ID: "lb_there"}, "lb_deleted": {ID: "lb_deleted", Deleted: time.Now()}}
	list := func(n int) string { return "[" + strings.TrimSuffix(strings.Repeat(`"a",`, n), ",") + "]" }
	for name, c := range map[string]struct {
		written string
		want    []Mistake
	}{
		"nothing": {above + `{"do":"moveThread","args":{"thread":{"ref":"message.thread"},"place":{"id":"archive"}}},{"stop":true}`, nil},
		"every comparison": {above +
			`{"if":["message.subject","is",["",{"ref":"message.from"}]]},{"if":["message.from","isNot",["a"]]},` +
			`{"if":["message.subject","contains",["a"]]},{"if":["message.domains","containsNot",["a",{"ref":"message.from"}]]},` +
			`{"if":["message.to","endsWith",["@a"]]},{"if":["message.subject","startsWith",["a"]]},` +
			`{"if":["message.toCount","atLeast",[2]]},{"if":["thread.place","is",[{"id":"day"},{"ref":"thread.place"}]]},` +
			`{"if":["thread.labels","contains",[{"id":"flagged"},{"id":"lb_there"}]]},` +
			`{"if":["message.thread","isNot",[{"ref":"message.thread"}]]},{"if":["thread.labels","exists"]},{"if":["message.from","missing"]}`, nil},
		"joinThread gives a thread": {asksMessage + `,` + ifIncoming +
			`,{"do":"joinThread","args":{"message":{"ref":"trigger.message"},"thread":{"id":"new"}}},` +
			`{"do":"moveThread","args":{"thread":{"ref":"joinThread.thread"},"place":{"id":"spam"}}}`, nil},

		"no form":             {`{}`, []Mistake{{"/steps/0", malformed}}},
		"two forms":           {`{"run":"message","stop":true,"args":{"message":{"ref":"trigger.message"}}}`, []Mistake{{"/steps/0", malformed}}},
		"a stop with args":    {`{"stop":true,"args":{"a":1}}`, []Mistake{{"/steps/0", malformed}}},
		"after a stop":        {`{"stop":true},` + asksMessage + `,` + ifIncoming, []Mistake{{"/steps/1", afterStop}}},
		"an unknown module":   {`{"run":"contacts","args":{"a":null}},{"if":["contacts.id","is",[{"id":"a"}]]}`, []Mistake{{"/steps/0/run", unknownModule}}},
		"an unknown action":   {above + `{"do":"notify","args":{"phone":true}}`, []Mistake{{"/steps/3/do", unknownAction}}},
		"an action first":     {asksMessage + `,{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"read":true}}`, []Mistake{{"/steps/1/do", beforeAnyIf}}},
		"a value from nobody": {`{"if":["order.number","exists"]}`, []Mistake{{"/steps/0/if/0", unknownValue}}},
		"a value from below":  {ifIncoming + `,` + asksMessage, []Mistake{{"/steps/0/if/0", unknownValue}}},
		"a step's own value": {asksMessage + `,` + ifIncoming +
			`,{"do":"joinThread","args":{"message":{"ref":"trigger.message"},"thread":{"ref":"joinThread.thread"}}}`,
			[]Mistake{{"/steps/2/args/thread", unknownValue}}},
		"a value that isn't given": {above + `{"if":["message.type","exists"]},{"if":["message","exists"]},{"if":["trigger.thread","exists"]}`,
			[]Mistake{{"/steps/3/if/0", unknownValue}, {"/steps/4/if/0", unknownValue}, {"/steps/5/if/0", unknownValue}}},
		"a value from an action that gives none": {
			above + `{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"read":true}},{"if":["setMessage.read","exists"]}`,
			[]Mistake{{"/steps/4/if/0", unknownValue}}},
		"the arguments": {above + `{"do":"moveThread","args":{"a/b~":1,"thread":{"ref":"trigger.message"}}}`,
			[]Mistake{{"/steps/3/args/a~1b~0", unknownArgument}, {"/steps/3/args/thread", wrongKind}, {"/steps/3/args/place", missing}}},
		"no arguments": {`{"run":"message"}`, []Mistake{{"/steps/0/args/message", missing}}},
		"two places": {above + `{"do":"moveThread","args":{"thread":{"ref":"message.thread"},"place":{"id":"now"}}},` +
			`{"do":"moveThread","args":{"thread":{"ref":"message.thread"},"place":{"id":"desk"}}}`, []Mistake{{"/steps/4/do", onlyFirstCounts}}},
		"read and unread": {above + `{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"read":true}},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"read":false}}`, []Mistake{{"/steps/4/do", onlyFirstCounts}}},
		"places that it can't move to": {above + `{"do":"moveThread","args":{"thread":{"ref":"message.thread"},"place":{"id":"day"}}}`,
			[]Mistake{{"/steps/3/args/place", needsTimer}}},
		"a place that isn't there": {above + `{"do":"moveThread","args":{"thread":{"ref":"message.thread"},"place":{"id":"flagged"}}}`,
			[]Mistake{{"/steps/3/args/place", notThere}}},
		"a place by reference": {above + `{"do":"moveThread","args":{"thread":{"ref":"message.thread"},"place":{"ref":"thread.place"}}}`,
			[]Mistake{{"/steps/3/args/place", wrongKind}}},
		"a thread that somebody picked": {
			above + `{"do":"moveThread","args":{"thread":{"id":"new"},"place":{"id":"now"}}},` +
				`{"do":"joinThread","args":{"message":{"id":"a"},"thread":{"id":"a"}}},{"run":"thread","args":{"thread":{"id":"a"}}}`,
			[]Mistake{
				{"/steps/3/args/thread", needsReference}, {"/steps/4/args/message", needsReference},
				{"/steps/4/args/thread", needsReference}, {"/steps/5/args/thread", needsReference},
			}},
		"labels to put on and take off": {above + `{"do":"labelThread","args":{"thread":{"ref":"message.thread"},"label":{"id":"lb_there"}}},` +
			`{"do":"labelThread","args":{"thread":{"ref":"message.thread"},"label":{"id":"flagged"}}},` +
			`{"do":"unlabelThread","args":{"thread":{"ref":"message.thread"},"label":{"id":"lb_there"}}}`, nil},
		"labels that a rule can't put on or take off": {above +
			`{"do":"labelThread","args":{"thread":{"ref":"message.thread"},"label":{"id":"lb_deleted"}}},` +
			`{"do":"labelThread","args":{"thread":{"ref":"message.thread"},"label":{"id":"archive"}}},` +
			`{"do":"unlabelThread","args":{"thread":{"ref":"message.thread"},"label":{"id":"unread"}}},` +
			`{"do":"unlabelThread","args":{"thread":{"ref":"message.thread"},"label":{"ref":"thread.labels"}}}`,
			[]Mistake{
				{"/steps/3/args/label", notThere}, {"/steps/4/args/label", notThere}, {"/steps/5/args/label", notThere},
				{"/steps/6/args/label", wrongKind},
			}},
		"forms of a value": {above + `{"if":["message.subject","is",[null,["a"],{},{"ref":1},{"id":"a","ref":"message.from"},{"id":"a"},1,true]]}`,
			[]Mistake{
				{"/steps/3/if/2/0", malformed}, {"/steps/3/if/2/1", malformed}, {"/steps/3/if/2/2", malformed}, {"/steps/3/if/2/3", malformed},
				{"/steps/3/if/2/4", malformed}, {"/steps/3/if/2/5", wrongKind}, {"/steps/3/if/2/6", wrongKind}, {"/steps/3/if/2/7", wrongKind},
			}},
		"forms of an if": {
			`{"if":[]},{"if":["a"]},{"if":[1,"is",["a"]]},{"if":["trigger.message",1]},{"if":["trigger.message","exists",[],1]}`,
			[]Mistake{{"/steps/0/if", malformed}, {"/steps/1/if", malformed}, {"/steps/2/if", malformed}, {"/steps/3/if", malformed}, {"/steps/4/if", malformed}}},
		"the list of an if": {
			above + `{"if":["message.from","isNot"]},{"if":["message.from","isNot",[]]},{"if":["message.from","isNot","a"]},` +
				`{"if":["message.from","isNot",` + list(21) + `]},{"if":["message.from","exists",["a"]]}`,
			[]Mistake{{"/steps/3/if/2", missing}, {"/steps/4/if/2", empty}, {"/steps/5/if/2", malformed}, {"/steps/6/if/2", tooMany}, {"/steps/7/if/2", malformed}}},
		"comparisons that can't be": {
			above + `{"if":["message.subject","matches",["a"]]},{"if":["message.to","is",["a"]]},{"if":["message.toCount","contains",[1]]},` +
				`{"if":["thread.labels","startsWith",["a"]]},{"if":["message.subject","atLeast",[1]]},{"if":["message.toCount","atLeast",["1"]]}`,
			[]Mistake{
				{"/steps/3/if/1", unknownComparison}, {"/steps/4/if/1", wrongKind}, {"/steps/5/if/1", wrongKind},
				{"/steps/6/if/1", wrongKind}, {"/steps/7/if/1", wrongKind}, {"/steps/8/if/2/0", wrongKind},
			}},
		"IDs of other kinds": {
			above + `{"if":["thread.place","is",[{"id":"lb_there"},"now",{"ref":"message.thread"}]]},{"if":["thread.labels","contains",[{"id":"now"},{"id":"unread"}]]}`,
			[]Mistake{
				{"/steps/3/if/2/0", notThere}, {"/steps/3/if/2/1", wrongKind}, {"/steps/3/if/2/2", wrongKind},
				{"/steps/4/if/2/0", notThere}, {"/steps/4/if/2/1", notThere},
			}},
		"labels that aren't there": {
			above + `{"if":["thread.labels","containsNot",[{"id":"lb_deleted"},{"id":"lb_never"}]]}`,
			[]Mistake{{"/steps/3/if/2/0", notThere}, {"/steps/3/if/2/1", notThere}}},
		"text": {
			above + `{"if":["message.subject","endsWith",[" "]]},{"if":["message.subject","contains",["","` + strings.Repeat("ā", 501) + `","` + strings.Repeat("ā", 500) + `"]]}`,
			[]Mistake{{"/steps/3/if/2/0", empty}, {"/steps/4/if/2/0", empty}, {"/steps/4/if/2/1", tooLong}}},
	} {
		r := Rule{ID: "a", When: Arrives, Name: "A", Steps: steps(t, c.written)}
		if got := mistakes(r, own); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: it gives %v, and not %v", name, got, c.want)
		}
	}
}

func TestTheMistakesOutsideTheSteps(t *testing.T) {
	good := func() Rule { return Rule{ID: "a", When: Arrives, Name: "A", Steps: steps(t, asksMessage)} }
	for name, c := range map[string]struct {
		change func(*Rule)
		want   []Mistake
	}{
		"none":                      {func(*Rule) {}, nil},
		"an ID that says who":       {func(r *Rule) { r.ID = "you" }, []Mistake{{"/id", reserved}}},
		"an ID of core's":           {func(r *Rule) { r.ID = rules.After[0].ID }, []Mistake{{"/id", reserved}}},
		"an event that doesn't run": {func(r *Rule) { r.When = "thread.moved" }, []Mistake{{"/when", unknownEvent}}},
		"no name to see":            {func(r *Rule) { r.Name = " " }, []Mistake{{"/name", empty}}},
		"too long": {func(r *Rule) {
			long := `"` + strings.Repeat("a", 500) + `",`
			r.Steps = steps(t, asksMessage+`,{"if":["message.subject","contains",[`+strings.TrimSuffix(strings.Repeat(long, 20), ",")+`]]}`)
		}, []Mistake{{"", tooLong}}},
		"off, and wrong in two ways": {func(r *Rule) { r.Enabled, r.ID, r.Steps = new(false), "core", steps(t, `{"run":"a"}`) },
			[]Mistake{{"/id", reserved}, {"/steps/0/run", unknownModule}}},
	} {
		r := good()
		c.change(&r)
		if got := mistakes(r, nil); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: it gives %v, and not %v", name, got, c.want)
		}
	}
}

func TestTheStartingRulesHaveNoMistakes(t *testing.T) {
	for _, r := range starting() {
		if got := mistakes(r, nil); got != nil {
			t.Errorf("%s has %v", r.ID, got)
		}
	}
}
