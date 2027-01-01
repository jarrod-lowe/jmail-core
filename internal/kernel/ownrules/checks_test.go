package ownrules

import (
	"encoding/json/v2"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
)

const (
	asksMessage = `{"run":"message","args":{"message":{"ref":"trigger.message"}}}`
	asksGitHub  = `{"run":"github","args":{"message":{"ref":"trigger.message"}}}`
	asksMadeUp  = `{"run":"madeup","args":{"message":{"ref":"trigger.message"}}}`
	asksThread  = `{"run":"thread","args":{"thread":{"ref":"message.thread"}}}`
	ifIncoming  = `{"if":["message.incoming","is",[true]]}`
	above       = asksMessage + `,` + asksThread + `,` + ifIncoming + `,` // so what comes after is step 3
	picked      = `{"id":"mfrggzdfmztwq2lknnwg23tpob"}`
)

func steps(t *testing.T, written string) (found []Step) {
	t.Helper()
	if err := json.Unmarshal([]byte("["+written+"]"), &found); err != nil {
		t.Fatal(err)
	}
	return found
}

func TestTheMistakesInSteps(t *testing.T) {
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
			`{"if":["thread.labels","contains",[{"id":"flagged"},{"id":"lb_a"}]]},` +
			`{"if":["message.thread","isNot",[{"ref":"message.thread"}]]},{"if":["thread.labels","exists"]},{"if":["message.from","missing"]}`, nil},
		"joinThread gives a thread": {asksMessage + `,` + ifIncoming +
			`,{"do":"joinThread","args":{"message":{"ref":"trigger.message"},"thread":{"id":"new"}}},` +
			`{"do":"moveThread","args":{"thread":{"ref":"joinThread.thread"},"place":{"id":"spam"}}}`, nil},

		"what setMessage sets": {asksMessage + `,{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"senderKind":"person"}},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"read":false,"senderKind":"unknown"}},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"senderKind":{"ref":"message.senderKind"}}}`, nil},
		"a kind of sender": {asksMessage + `,{"if":["message.senderKind","is",["organisation","bulk"]]},{"if":["message.senderKind","isNot",["notification"]]},` +
			`{"if":["message.senderKind","exists"]}`, nil},

		// These do nothing, or too much, but it is clear what they say. That is up to whoever makes the rule.
		"an action before any if": {asksMessage + `,{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"read":true}}`, nil},
		"steps after a stop":      {`{"stop":true},` + asksMessage + `,` + ifIncoming, nil},
		"an action twice": {above + `{"do":"moveThread","args":{"thread":{"ref":"message.thread"},"place":{"id":"now"}}},` +
			`{"do":"moveThread","args":{"thread":{"ref":"message.thread"},"place":{"id":"desk"}}}`, nil},
		"a text that all have, and one that none has": {
			above + `{"if":["message.subject","startsWith",[" "]]},{"if":["message.subject","contains",[""]]}`, nil},

		"a text that is too long": {
			above + `{"if":["message.subject","contains",["` + strings.Repeat("ā", 501) + `","` + strings.Repeat("ā", 500) + `"]]}`,
			[]Mistake{{"/steps/3/if/2/0", tooLong}}},
		"no form":             {`{}`, []Mistake{{"/steps/0", malformed}}},
		"two forms":           {`{"run":"message","stop":true,"args":{"message":{"ref":"trigger.message"}}}`, []Mistake{{"/steps/0", malformed}}},
		"a stop with args":    {`{"stop":true,"args":{"a":1}}`, []Mistake{{"/steps/0", malformed}}},
		"an unknown module":   {`{"run":"contacts","args":{"a":null}},{"if":["contacts.id","is",[{"id":"a"}]]}`, []Mistake{{"/steps/0/run", unknownModule}}},
		"an unknown action":   {above + `{"do":"notify","args":{"phone":true}}`, []Mistake{{"/steps/3/do", unknownAction}}},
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
		"nothing to set": {asksMessage + `,{"do":"setMessage","args":{"message":{"ref":"trigger.message"}}},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"colour":"a"}},{"do":"setMessage"}`,
			[]Mistake{
				{"/steps/1/args", missing}, {"/steps/2/args/colour", unknownArgument}, {"/steps/2/args", missing},
				{"/steps/3/args/message", missing}, {"/steps/3/args", missing},
			}},
		"what can't be set": {asksMessage + `,{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"read":"yes","senderKind":"robot"}},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"senderKind":"Person"}},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"senderKind":{"ref":"message.subject"}}},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"senderKind":{"id":"person"}}},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"senderKind":true}}`,
			[]Mistake{
				{"/steps/1/args/read", wrongKind}, {"/steps/1/args/senderKind", notThere}, {"/steps/2/args/senderKind", notThere},
				{"/steps/3/args/senderKind", wrongKind}, {"/steps/4/args/senderKind", wrongKind}, {"/steps/5/args/senderKind", wrongKind},
			}},
		"what a kind of sender can't be compared with": {
			asksMessage + `,{"if":["message.senderKind","is",["person","friend",{"ref":"message.subject"}]]},{"if":["message.senderKind","startsWith",["p"]]},` +
				`{"if":["message.subject","is",[{"ref":"message.senderKind"}]]}`,
			[]Mistake{
				{"/steps/1/if/2/1", notThere}, {"/steps/1/if/2/2", wrongKind}, {"/steps/2/if/1", wrongKind}, {"/steps/3/if/2/0", wrongKind},
			}},
		"what a message is about": {asksGitHub + `,{"if":["github.about","exists"]},{"if":["github.about","missing"]},{"if":["github.result","is",["failed","merged"]]},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"about":{"ref":"github.about"}}}`, nil},
		"what can't say what it is about": {asksGitHub + `,{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"about":"a"}},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"about":{"key":"a"}}},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"about":{"id":"a"}}},` +
			`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"about":{"ref":"github.repo"}}}`,
			[]Mistake{
				{"/steps/1/args/about", wrongKind}, {"/steps/2/args/about", malformed}, {"/steps/3/args/about", wrongKind}, {"/steps/4/args/about", wrongKind},
			}},
		"what it is about compared with something": {
			asksGitHub + `,{"if":["github.about","is",[{"ref":"github.about"}]]},{"if":["github.about","contains",["a"]]},{"if":["github.repo","is",[{"ref":"github.about"}]]}`,
			[]Mistake{{"/steps/1/if/1", wrongKind}, {"/steps/2/if/1", wrongKind}, {"/steps/3/if/2/0", wrongKind}}},
		"no arguments": {`{"run":"message"}`, []Mistake{{"/steps/0/args/message", missing}}},
		"any place":    {above + `{"do":"moveThread","args":{"thread":{"ref":"message.thread"},"place":{"id":"day"}}}`, nil},
		"a place that isn't there": {above + `{"do":"moveThread","args":{"thread":{"ref":"message.thread"},"place":{"id":"flagged"}}}`,
			[]Mistake{{"/steps/3/args/place", notThere}}},
		"a place by reference": {above + `{"do":"moveThread","args":{"thread":{"ref":"message.thread"},"place":{"ref":"thread.place"}}}`, nil},
		"a thread that somebody picked": {
			asksMessage + `,` + ifIncoming + `,{"do":"joinThread","args":{"message":{"ref":"trigger.message"},"thread":` + picked + `}},` +
				`{"run":"thread","args":{"thread":{"ref":"joinThread.thread"}}},{"if":["thread.id","is",[` + picked + `]]},` +
				`{"do":"moveThread","args":{"thread":` + picked + `,"place":{"id":"archive"}}},{"run":"thread","args":{"thread":` + picked + `}}`, nil},
		"what isn't the ID of a thread": {
			above + `{"do":"moveThread","args":{"thread":{"id":"new"},"place":{"id":"now"}}},` +
				`{"do":"joinThread","args":{"message":{"id":"a"},"thread":{"id":"a"}}},{"run":"thread","args":{"thread":{"id":"a"}}},` +
				`{"if":["thread.id","is",[{"id":"AAAAAAAAAAAAAAAAAAAAAAAAAA"},"aaaaaaaaaaaaaaaaaaaaaaaaaa"]]}`,
			[]Mistake{
				{"/steps/3/args/thread", malformed}, {"/steps/4/args/message", needsReference},
				{"/steps/4/args/thread", malformed}, {"/steps/5/args/thread", malformed}, {"/steps/6/if/2/0", malformed},
				{"/steps/6/if/2/1", wrongKind},
			}},
		"labels to put on and take off": {above + `{"do":"labelThread","args":{"thread":{"ref":"message.thread"},"label":{"id":"lb_a"}}},` +
			`{"do":"labelThread","args":{"thread":{"ref":"message.thread"},"label":{"id":"flagged"}}},` +
			`{"do":"unlabelThread","args":{"thread":{"ref":"message.thread"},"label":{"id":"lb_a"}}}`, nil},
		"labels that a rule can't put on or take off": {above +
			`{"do":"labelThread","args":{"thread":{"ref":"message.thread"},"label":{"id":"spam"}}},` +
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
			above + `{"if":["thread.place","is",[{"id":"lb_a"},"now",{"ref":"message.thread"}]]},{"if":["thread.labels","contains",[{"id":"now"},{"id":"unread"}]]}`,
			[]Mistake{
				{"/steps/3/if/2/0", notThere}, {"/steps/3/if/2/1", wrongKind}, {"/steps/3/if/2/2", wrongKind},
				{"/steps/4/if/2/0", notThere}, {"/steps/4/if/2/1", notThere},
			}},
	} {
		r := Rule{ID: "a", When: Arrives, Name: "A", Steps: steps(t, c.written)}
		if got := mistakes(r); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: it gives %v, and not %v", name, got, c.want)
		}
	}
}

// A choice that one module gives can be used where another choice goes only if it can be nothing else.
func TestAChoiceFromAModule(t *testing.T) {
	choice := func(key string, values ...string) manifest.Variable {
		return manifest.Variable{Key: key, Type: manifest.Type{Kind: manifest.Choice, Values: values}}
	}
	withModule(t, Does{Name: "made-up", Gives: []manifest.Variable{choice("some", "person", "bulk"), choice("other", "person", "robot")}})
	set := `{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"senderKind":{"ref":"made-up.`
	r := Rule{ID: "a", When: Arrives, Name: "A", Steps: steps(t, `{"run":"made-up"},`+set+`some"}}},`+set+`other"}}},{"if":["made-up.other","is",["robot","bulk"]]}`)}
	if got, want := mistakes(r), []Mistake{{"/steps/2/args/senderKind", wrongKind}, {"/steps/3/if/2/1", notThere}}; !reflect.DeepEqual(got, want) {
		t.Errorf("it gives %v, and not %v", got, want)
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
		"an event that doesn't run": {func(r *Rule) { r.When = "message.saved" }, []Mistake{{"/when", unknownEvent}}},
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
		if got := mistakes(r); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: it gives %v, and not %v", name, got, c.want)
		}
	}
}

// A rule can use the variables of a type that registered, and nothing else of one.
func TestTheMistakesWithATypesVariables(t *testing.T) {
	madeUp := madeuptype.WithVariables("madeup")
	good := `{"run":"madeup","args":{"message":{"ref":"trigger.message"}}},{"if":["madeup.scan","is",["unsure"]]},{"if":["madeup.list","endsWith",["a"]]},` +
		`{"if":["madeup.size","atLeast",[2]]},{"if":["madeup.isUrgent","isNot",[true]]}`
	later := madeUp
	later.Variables = append(slices.Clone(later.Variables), contract.Variable{Key: "colour", Kind: "later"})
	taken := madeuptype.WithVariables("github")
	for name, c := range map[string]struct {
		written string
		types   []contract.Manifest
		want    []Mistake
	}{
		"all of them":                   {good, []contract.Manifest{madeuptype.WithVariables("other"), madeUp}, nil},
		"no such type":                  {asksMadeUp, nil, []Mistake{{"/steps/0/run", unknownModule}}},
		"a type with none":              {asksMadeUp, []contract.Manifest{madeuptype.Manifest("madeup")}, []Mistake{{"/steps/0/run", unknownModule}}},
		"another value":                 {asksMadeUp + `,{"if":["madeup.scan","is",["fine"]]}`, []contract.Manifest{madeUp}, []Mistake{{"/steps/1/if/2/0", notThere}}},
		"another variable":              {asksMadeUp + `,{"if":["madeup.suspect","is",[true]]}`, []contract.Manifest{madeUp}, []Mistake{{"/steps/1/if/0", unknownValue}}},
		"a kind that core doesn't know": {asksMadeUp + `,{"if":["madeup.colour","exists"]}`, []contract.Manifest{later}, []Mistake{{"/steps/1/if/0", unknownValue}}},
		"no message":                    {`{"run":"madeup"}`, []contract.Manifest{madeUp}, []Mistake{{"/steps/0/args/message", missing}}},
		"a name that is core's now":     {asksGitHub + `,{"if":["github.scan","exists"]}`, []contract.Manifest{taken}, []Mistake{{"/steps/1/if/0", unknownValue}}},
	} {
		if got := mistakes(Rule{ID: "a", When: Arrives, Name: "A", Steps: steps(t, c.written)}, c.types...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: it gives %v, and not %v", name, got, c.want)
		}
	}
	if slices.ContainsFunc(Modules, func(d Does) bool { return d.Name == "madeup" }) || slices.Contains(Events[0].Modules, "madeup") {
		t.Error("core's own lists have the type too")
	}
}

func TestTheStartingRulesHaveNoMistakes(t *testing.T) {
	for _, r := range starting() {
		if got := mistakes(r); got != nil {
			t.Errorf("%s has %v", r.ID, got)
		}
	}
}

func TestRulesForWhenTimeComes(t *testing.T) {
	const looks = `{"run":"thread","args":{"thread":{"ref":"trigger.thread"}}},{"run":"timer","args":{"thread":{"ref":"trigger.thread"}}}`
	moves := func(place string) string {
		return `{"do":"moveThread","args":{"thread":{"ref":"trigger.thread"},"place":` + place + `}}`
	}
	for name, c := range map[string]struct {
		steps string
		want  []Mistake
	}{
		"where it goes":     {looks + `,` + moves(`{"ref":"timer.next"}`), nil},
		"somewhere else":    {looks + `,{"if":["timer.next","is",[{"id":"now"}]]},` + moves(`{"id":"inbox"}`), nil},
		"a label":           {`{"do":"labelThread","args":{"thread":{"ref":"trigger.thread"},"label":{"id":"flagged"}}}`, nil},
		"where it is":       {looks + `,` + moves(`{"ref":"thread.place"}`), nil},
		"where it waits":    {moves(`{"id":"day"}`), nil},
		"a message":         {`{"run":"message","args":{"message":{"ref":"trigger.message"}}}`, []Mistake{{"/steps/0/run", unknownModule}}},
		"marking a message": {`{"do":"setMessage","args":{"message":{"ref":"trigger.message"},"read":true}}`, []Mistake{{"/steps/0/do", unknownAction}}},
		"being there":       {looks + `,{"if":["thread.place","is",[{"ref":"timer.next"}]]},{"if":["thread.timer","exists"]}`, nil},
		"where it went":     {looks + `,` + moves(`{"ref":"thread.next"}`), []Mistake{{"/steps/2/args/place", unknownValue}}},
	} {
		if got := mistakes(Rule{ID: "a", When: TimeComes, Name: "A", Steps: steps(t, c.steps)}); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: it gives %v, and not %v", name, got, c.want)
		}
	}
}

// fiveOf is five arguments with this text.
func fiveOf(text string) (args string) {
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		args += `,"` + name + `":"` + text + `"`
	}
	return args
}

// What a timer keeps has names of the rule's own, and nobody knows what is there until a rule runs.
func TestRulesForTimers(t *testing.T) {
	const (
		asks = `{"run":"account"},{"run":"times","args":{"from":{"ref":"trigger.now"},"plusDays":7,"atHour":{"ref":"account.dayStartsAt"},"timeZone":{"ref":"account.timeZone"}}},` +
			`{"run":"timer","args":{"thread":{"ref":"trigger.thread"}}},{"run":"thread","args":{"thread":{"ref":"trigger.thread"}}}`
		at = `,"at":{"ref":"times.time"}`
	)
	sets := func(more string) string {
		return asks + `,{"do":"setTimer","args":{"thread":{"ref":"trigger.thread"}` + more + `}}`
	}
	compares := func(how string) string { return asks + `,{"if":["timer.what",` + how + `]}` }
	many := ""
	for n := range 10 {
		many += fmt.Sprintf(`,"v%d":%d`, n, n)
	}
	long := strings.Repeat("ā", MaxText)
	for name, c := range map[string]struct {
		steps string
		want  []Mistake
	}{
		"no values":          {sets(at), nil},
		"every kind":         {sets(at + `,"what":"newsletter","next":{"id":"archive"},"label":{"id":"lb_a"},"flag":{"id":"flagged"},"extraWeek":false,"times":2.5`), nil},
		"every reference":    {sets(at + `,"a":{"ref":"account.timeZone"},"b":{"ref":"account.dayStartsAt"},"c":{"ref":"thread.hasUnread"},"d":{"ref":"thread.place"},"e":{"ref":"timer.a"}`), nil},
		"as many as can be":  {sets(at + many), nil},
		"one too many":       {sets(at + many + `,"w":1`), []Mistake{{"/steps/4/args", tooMany}}},
		"no time":            {sets(`,"what":"a"`), []Mistake{{"/steps/4/args/at", missing}}},
		"a text for a time":  {sets(`,"at":"2027-01-08T18:00:00Z"`), []Mistake{{"/steps/4/args/at", wrongKind}}},
		"a value for a time": {sets(`,"at":{"ref":"timer.what"}`), []Mistake{{"/steps/4/args/at", wrongKind}}},
		"the time of one":    {sets(`,"at":{"ref":"timer.at"}`), nil},
		"a name of core's":   {sets(at + `,"by":"me"`), []Mistake{{"/steps/4/args/by", reserved}}},
		"badly written": {sets(at + `,"a/b":1,"What":1,"what.next":1,"":1`), []Mistake{
			{"/steps/4/args/", malformed}, {"/steps/4/args/What", malformed}, {"/steps/4/args/a~1b", malformed}, {"/steps/4/args/what.next", malformed},
		}},
		"what it can't keep": {
			sets(at + `,"a":{"ref":"trigger.now"},"b":{"ref":"trigger.thread"},"c":{"id":"nowhere"},"d":{"ref":"thread.labels"},"e":["a"],"f":1e126,"g":{"id":"lb_` + strings.Repeat("a", 30) + `"}`), []Mistake{
				{"/steps/4/args/a", wrongKind}, {"/steps/4/args/b", wrongKind}, {"/steps/4/args/c", notThere}, {"/steps/4/args/d", wrongKind},
				{"/steps/4/args/e", malformed}, {"/steps/4/args/f", wrongKind}, {"/steps/4/args/g", notThere},
			},
		},
		"the longest text": {sets(at + `,"a":"` + long + `"`), nil},
		"the most text":    {sets(at + fiveOf(long)), nil},
		"too much of it":   {sets(at + fiveOf(long) + `,"f":"a"`), []Mistake{{"/steps/4/args", tooLong}}},
		"a longer one":     {sets(at + `,"a":"` + long + `a"`), []Mistake{{"/steps/4/args/a", tooLong}}},

		"compared with anything": {compares(`"is",["a",1,true,{"id":"now"},{"id":"lb_a"},{"ref":"account.timeZone"},{"ref":"timer.other"}]`), nil},
		"contains":               {compares(`"contains",["a"]`), nil},
		"at least":               {compares(`"atLeast",[2]`), nil},
		"being there":            {compares(`"missing"`), nil},
		"with what isn't there":  {compares(`"is",[{"id":"nowhere"}]`), []Mistake{{"/steps/4/if/2/0", notThere}}},
		"who set it":             {asks + `,{"if":["timer.by","is",["you","rule:a"]]}`, nil},
		"when it comes":          {asks + `,{"if":["timer.at","exists"]}`, nil},
		"comparing that":         {asks + `,{"if":["timer.at","is",[{"ref":"trigger.now"}]]}`, []Mistake{{"/steps/4/if/1", wrongKind}}},
		"what no name can be":    {asks + `,{"if":["timer.What","exists"]},{"if":["timer.a.b","exists"]},{"if":["timer.thread","exists"]}`, []Mistake{{"/steps/4/if/0", unknownValue}, {"/steps/5/if/0", unknownValue}, {"/steps/6/if/0", unknownValue}}},
		"as the others want it": {asks + `,{"do":"moveThread","args":{"thread":{"ref":"trigger.thread"},"place":{"ref":"timer.next"}}},` +
			`{"do":"labelThread","args":{"thread":{"ref":"trigger.thread"},"label":{"ref":"timer.label"}}},` +
			`{"run":"times","args":{"from":{"ref":"timer.at"},"plusHours":{"ref":"timer.more"},"timeZone":{"ref":"timer.zone"}}}`, nil},
		"as a thread": {asks + `,{"run":"thread","args":{"thread":{"ref":"timer.other"}}}`, []Mistake{{"/steps/4/args/thread", wrongKind}}},
		"from another": {`{"run":"times","args":{"from":"now","zone":"a"}}`, []Mistake{
			{"/steps/0/args/from", wrongKind}, {"/steps/0/args/zone", unknownArgument}, {"/steps/0/args/timeZone", missing},
		}},
	} {
		for _, when := range []string{TimeComes, Moved} {
			if got := mistakes(Rule{ID: "a", When: when, Name: "A", Steps: steps(t, c.steps)}); !reflect.DeepEqual(got, c.want) {
				t.Errorf("%s: it gives %v, and not %v", name, got, c.want)
			}
		}
	}
	arrives := `{"do":"setTimer","args":{"thread":{"id":"` + strings.Repeat("a", 26) + `"},"at":{"ref":"trigger.now"}}}`
	if got := mistakes(Rule{ID: "a", When: Arrives, Name: "A", Steps: steps(t, arrives)}); got != nil {
		t.Errorf("when a message arrives, it gives %v", got)
	}
	if MaxText != lists.MaxTimerText {
		t.Error("a text that a rule can write is too long for a timer")
	}
}
