package ownrules

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
)

// withModule has a made-up module, for messages that arrive, until the test ends.
func withModule(t *testing.T, d Does) {
	t.Helper()
	hadModules, hadEvents := Modules, Events
	t.Cleanup(func() { Modules, Events = hadModules, hadEvents })
	Modules = append(slices.Clone(Modules), d)
	Events = slices.Clone(Events)
	Events[0].Modules = append(slices.Clone(Events[0].Modules), d.Name)
}

// of is a type of this kind, with choices if it needs them.
func of(kind manifest.Kind) manifest.Type {
	if kind == manifest.Choice {
		return manifest.Type{Kind: kind, Values: []string{"one", "two"}}
	}
	return manifest.Type{Kind: kind}
}

// written is something of every form that there is, for a value of any kind.
func written(kind Kind) map[string]any {
	all := map[string]any{
		"text": "text", "number": 1.0, "yesNo": true, "choice": "two", "no choice": "three", "no ID": map[string]any{"id": "Nothing"},
		"own thread": map[string]any{"id": strings.Repeat("a", 26)}, "own label": map[string]any{"id": "lb_a"},
	}
	for _, k := range Kinds {
		all["ref "+string(k.Kind)] = map[string]any{"ref": "made-up." + string(k.Kind)}
		if k.IDs != nil {
			for _, id := range k.IDs() {
				all["id "+id] = map[string]any{"id": id}
			}
		}
	}
	return all
}

// offered says which of written a client would offer for a kind, from nothing but the lists.
func offered(kind Kind) map[string]bool {
	can := map[string]bool{}
	switch kind.Written {
	case FormText:
		can["text"], can["choice"], can["no choice"] = true, true, true // each is a text
	case FormAny:
		can["text"], can["choice"], can["no choice"], can["number"], can["yesNo"] = true, true, true, true, true
		fallthrough
	case FormID:
		for _, id := range kind.IDs() {
			can["id "+id] = true
		}
		if kind.Of != "" {
			can["own "+string(kind.Of)] = true
		}
	case "":
	default:
		can[string(kind.Written)] = true
	}
	for _, k := range kind.Refs {
		can["ref "+string(k)] = true
	}
	return can
}

// A client that goes by the lists offers all that can be saved, and nothing else.
func TestTheChecksTakeWhatTheListsOffer(t *testing.T) {
	makes := Does{Name: "made-up"}
	for _, k := range Kinds {
		makes.Gives = append(makes.Gives, manifest.Variable{Key: string(k.Kind), Type: of(k.Kind)})
	}
	withModule(t, makes)
	for _, k := range Kinds {
		withModule(t, Does{Name: "takes-" + string(k.Kind), Takes: []manifest.Arg{{Key: "it", Type: of(k.Kind), Needed: true}}})
	}
	taken := func(what string, want bool, s Step) {
		t.Helper()
		r := Rule{ID: "a", When: Arrives, Name: "A", Steps: []Step{{Run: "made-up"}, s}}
		if got := mistakes(r); (got == nil) != want {
			t.Errorf("%s: it is offered is %v, and saving it finds %v", what, want, got)
		}
	}
	for _, k := range Kinds {
		can := offered(k)
		for form, value := range written(k) {
			taken(form+" for a "+string(k.Kind), can[form], Step{Run: "takes-" + string(k.Kind), Args: map[string]any{"it": value}})
		}
		item := k
		if k.ListOf != "" {
			item = kindOf(k.ListOf)
		}
		for _, c := range Comparisons {
			ref, compares := "made-up."+string(k.Kind), slices.Contains(k.Compare, c.Name)
			if !c.TakesValues {
				taken(string(k.Kind)+" "+c.Name, true, Step{If: []any{ref, c.Name}})
				continue
			}
			can := offered(item)
			for form, value := range written(item) {
				taken(string(k.Kind)+" "+c.Name+" "+form, compares && can[form], Step{If: []any{ref, c.Name, []any{value}}})
			}
		}
	}
}

// Whether a value is there can be asked of every kind that a module, an action or an event gives.
func TestEveryValuesKindCanBeCompared(t *testing.T) {
	for _, d := range append(slices.Clone(Modules), Actions...) {
		for _, v := range d.Gives {
			for _, c := range Comparisons {
				if !c.TakesValues && !slices.Contains(kindOf(v.Kind).Compare, c.Name) {
					t.Errorf("the kind of %s.%s has no %s", d.Name, v.Key, c.Name)
				}
			}
		}
	}
	for _, k := range Kinds {
		for _, how := range k.Compare {
			if !slices.ContainsFunc(Comparisons, func(c Comparison) bool { return c.Name == how }) {
				t.Errorf("%s has the comparison %s, which there isn't", k.Kind, how)
			}
		}
	}
}

// What an event doesn't list can't be saved in a rule for it.
func TestWhatIsNotForAnEvent(t *testing.T) {
	had := Events
	defer func() { Events = had }()
	Events = []Event{{When: "thread.moved", Gives: []manifest.Variable{gives("thread", manifest.Thread)}, Modules: []string{"thread"}, Actions: []string{"moveThread"}}}
	r := Rule{ID: "a", When: "thread.moved", Name: "A", Steps: steps(t, `{"run":"thread","args":{"thread":{"ref":"trigger.thread"}}},`+
		`{"do":"moveThread","args":{"thread":{"ref":"trigger.thread"},"place":{"id":"now"}}},`+
		`{"run":"github","args":{"message":{"ref":"trigger.message"}}},{"if":["github.result","is",["failed"]]},`+
		`{"do":"labelThread","args":{"thread":{"ref":"trigger.thread"},"label":{"id":"flagged"}}}`)}
	if got, want := mistakes(r), []Mistake{{"/steps/2/run", unknownModule}, {"/steps/4/do", unknownAction}}; !reflect.DeepEqual(got, want) {
		t.Errorf("it gives %v, and not %v", got, want)
	}
}

// A new module or action has to be put in the list of an event, or no rule can use it.
func TestEveryModuleAndActionIsForAnEvent(t *testing.T) {
	check := func(what string, all []Does, of func(Event) []string) {
		var listed []string
		for _, e := range Events {
			for _, name := range of(e) {
				if _, there := doesOf(all, name); !there {
					t.Errorf("%s lists the %s %s, which there isn't", e.When, what, name)
				}
				listed = append(listed, name)
			}
		}
		for _, d := range all {
			if !slices.Contains(listed, d.Name) {
				t.Errorf("the %s %s is for no event", what, d.Name)
			}
		}
	}
	check("module", Modules, func(e Event) []string { return e.Modules })
	check("action", Actions, func(e Event) []string { return e.Actions })
}

// wanted are the phrases that English has to have: those that handlers/api asks for.
func wanted() map[string]bool {
	all := map[string]bool{}
	name := func(key string) { all["name."+key] = true }
	both := func(key string) { name(key); all["about."+key] = true }
	choices := func(key string, is manifest.Type) {
		for _, value := range is.Values {
			name(key + "." + value)
		}
	}
	given := func(key string, values []manifest.Variable) {
		for _, v := range values {
			both(key + ".gives." + v.Key)
			choices(key+".gives."+v.Key, v.Type)
		}
	}
	for _, key := range []string{Trigger, "yes", "no", "thread." + NewThread} {
		name(key)
	}
	for _, form := range StepForms {
		name("step." + form)
	}
	for _, c := range Comparisons {
		name("comparison." + c.Name)
	}
	for _, e := range Events {
		both("event." + e.When)
		given("event."+e.When, e.Gives)
	}
	for what, list := range map[string][]Does{"module": Modules, "action": Actions} {
		for _, d := range list {
			both(what + "." + d.Name)
			given(what+"."+d.Name, d.Gives)
			for _, a := range d.Takes {
				name("argument." + a.Key)
				choices("argument."+a.Key, a.Type)
			}
		}
	}
	return all
}

func TestEverythingHasAPhrase(t *testing.T) {
	phrases, err := Phrases()
	if err != nil {
		t.Fatal(err)
	}
	needed := wanted()
	for key := range needed {
		if strings.TrimSpace(phrases["en"][key]) == "" {
			t.Errorf("there is no English phrase %s", key)
		}
	}
	for language, some := range phrases {
		for _, key := range slices.Sorted(maps.Keys(some)) {
			if !needed[key] {
				t.Errorf("nothing uses the phrase %s in %s", key, language)
			}
			if strings.ContainsAny(some[key], "{}<>") {
				t.Errorf("%s in %s isn't plain text", key, language)
			}
		}
	}
}

// Two arguments of the same name share a phrase, so they have to have the same choices.
func TestArgumentsOfOneNameAreAlike(t *testing.T) {
	had := map[string]manifest.Type{}
	for _, d := range append(slices.Clone(Modules), Actions...) {
		for _, a := range d.Takes {
			if is, there := had[a.Key]; there && !slices.Equal(is.Values, a.Values) {
				t.Errorf("the argument %s of %s has other choices than another of that name", a.Key, d.Name)
			}
			had[a.Key] = a.Type
		}
	}
}
