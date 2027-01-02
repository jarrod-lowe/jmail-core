package ownrules

import (
	_ "embed"
	"encoding/json/v2"
	"errors"
	"slices"
	"sync"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
)

// This file has what a rule can be made of. A rule is checked with these lists when it is saved, and GET /v1/rule-parts gives
// them to clients, with the phrases in parts.json. "What a rule can be made of" in RULES.md describes it.

// The limits on a rule.
const (
	MaxSteps  = 20     // the API's document has this too, and refuses more
	MaxValues = 20     // in an if
	MaxText   = 500    // characters in a text that is written in a step
	MaxBytes  = 10_000 // of a rule as JSON, as the rules are read for each message that comes in
)

// Trigger is what the values of an event have in front, where those of a step have its module or action.
const Trigger = "trigger"

// TriggerNow is the one that every event gives: when it happened.
const TriggerNow = "now"

// StepForms are what a step can be.
var StepForms = []string{"run", "if", "do", "stop"}

// Event is something that rules run on.
type Event struct {
	When  string
	Gives []manifest.Variable
	// Those that a rule for it can use, by name.
	Modules, Actions []string
}

// Events are those that there are so far, in the order that they are shown.
var Events = []Event{{
	When:    Arrives,
	Gives:   []manifest.Variable{gives("message", manifest.Message), gives(TriggerNow, manifest.Moment)},
	Modules: []string{"message", "contacts", "findThread", "thread", "timer", "times", "account", "github"},
	Actions: []string{"joinThread", "moveThread", "labelThread", "unlabelThread", "setTimer", "setMessage"},
}, {
	When:    Saved,
	Gives:   []manifest.Variable{gives("message", manifest.Message), gives(TriggerNow, manifest.Moment)},
	Modules: []string{"message", "contacts", "thread", "timer", "times", "account"},
	Actions: []string{"joinThread", "moveThread", "labelThread", "unlabelThread", "setTimer"},
}, {
	When:    TimeComes,
	Gives:   []manifest.Variable{gives("thread", manifest.Thread), gives(TriggerNow, manifest.Moment)},
	Modules: []string{"contacts", "thread", "timer", "times", "account"},
	Actions: []string{"moveThread", "labelThread", "unlabelThread", "setThread", "setTimer"},
}, {
	When:    Moved,
	Gives:   []manifest.Variable{gives("thread", manifest.Thread), gives("movedBy", manifest.Text), gives(TriggerNow, manifest.Moment)},
	Modules: []string{"contacts", "thread", "timer", "times", "account"},
	Actions: []string{"moveThread", "labelThread", "unlabelThread", "setThread", "setTimer"},
}}

// EventOf gives the event that has this name, and says whether there is one. Types of message bring no events.
func EventOf(when string) (Event, bool) { return eventIn(Events, when) }

func eventIn(all []Event, when string) (Event, bool) {
	i := slices.IndexFunc(all, func(e Event) bool { return e.When == when })
	if i < 0 {
		return Event{}, false
	}
	return all[i], true
}

// Does is what a module or an action takes and gives.
type Does struct {
	Name     string
	Takes    []manifest.Arg
	NeedsAny bool // whether it needs at least one of those that it Takes but doesn't always need
	Gives    []manifest.Variable
	// TakesOwn is how many more arguments a rule can give it, under names of the rule's own: see IsOwnName. GivesOwn says whether
	// it gives values under such names. Nothing says what kind those are, so each is of the kind AValue.
	TakesOwn int
	GivesOwn bool
}

// Modules are those of the registry, as their manifests say. Types of message bring more: see PartsWith.
var Modules = func() []Does {
	all := make([]Does, len(modules.All))
	for i, m := range modules.All {
		all[i] = Does{Name: m.Module, Takes: m.Args, Gives: m.Variables, GivesOwn: m.GivesOwn}
	}
	return all
}()

// PartsWith are the Modules, and those of these types of message after them, and the Events with both. A message's type found
// what its module gives before core had the message, so that one is for a message that arrives.
func PartsWith(types []contract.Manifest) ([]Does, []Event) {
	allModules, events := slices.Clone(Modules), slices.Clone(Events)
	for _, t := range types {
		m, ok := modules.OfType(t)
		if !ok {
			continue
		}
		allModules = append(allModules, Does{Name: m.Module, Takes: m.Args, Gives: m.Variables})
		for i, e := range events {
			if e.When == Arrives { // for what somebody saves here, none of the type's code ran
				events[i].Modules = append(slices.Clone(e.Modules), m.Module)
			}
		}
	}
	return allModules, events
}

// Actions are those that there are. The package intake has their code, and a test there that these are right.
var Actions = []Does{
	{
		Name: "joinThread", Takes: []manifest.Arg{needs("message", manifest.Message), needs("thread", threadToJoin)},
		Gives: []manifest.Variable{gives("thread", manifest.Thread)},
	},
	{Name: "moveThread", Takes: []manifest.Arg{needs("thread", manifest.Thread), needs("place", manifest.Place)}},
	{Name: "labelThread", Takes: []manifest.Arg{needs("thread", manifest.Thread), needs("label", aLabel)}},
	{Name: "unlabelThread", Takes: []manifest.Arg{needs("thread", manifest.Thread), needs("label", aLabel)}},
	{Name: "setThread", Takes: []manifest.Arg{needs("thread", manifest.Thread), needs("read", manifest.YesNo)}},
	{
		Name: "setTimer", Takes: []manifest.Arg{needs("thread", manifest.Thread), needs("at", manifest.Moment)},
		TakesOwn: lists.MaxTimerValues,
	},
	{Name: "setMessage", NeedsAny: true, Takes: []manifest.Arg{
		needs("message", manifest.Message),
		{Key: "read", Type: manifest.Type{Kind: manifest.YesNo}},
		{Key: "senderKind", Type: manifest.Type{Kind: manifest.Choice, Values: modules.SenderKinds}},
		{Key: "about", Type: manifest.Type{Kind: manifest.About}},
	}},
}

func needs(key string, kind manifest.Kind) manifest.Arg {
	return manifest.Arg{Key: key, Type: manifest.Type{Kind: kind}, Needed: true}
}

func gives(key string, kind manifest.Kind) manifest.Variable {
	return manifest.Variable{Key: key, Type: manifest.Type{Kind: kind}}
}

func doesOf(all []Does, name string) (Does, bool) {
	i := slices.IndexFunc(all, func(d Does) bool { return d.Name == name })
	if i < 0 {
		return Does{}, false
	}
	return all[i], true
}

// Comparison is a way for an if to compare a value.
type Comparison struct {
	Name        string
	TakesValues bool // whether it compares with a list of values, and not with nothing
}

// Comparisons are those that there are.
var Comparisons = []Comparison{
	{"is", true}, {"isNot", true},
	{"contains", true}, {"containsNot", true},
	{"startsWith", true}, {"endsWith", true},
	{"atLeast", true},
	{"exists", false}, {"missing", false},
}

// Those kinds that no module gives.
const (
	aLabel       manifest.Kind = "label"
	threadToJoin manifest.Kind = "threadToJoin" // a thread, or a new one
	AValue       manifest.Kind = "value"        // any that a timer can keep. Which, nobody knows until the rule runs
)

// Kind is what can be done with a kind of value.
type Kind struct {
	Kind   manifest.Kind
	ListOf manifest.Kind // what each of a list is, or nothing. An if compares a list with values of that kind
	// Compare are the comparisons that an if can make with one.
	Compare []string
	// Written is how one is written in a step, or nothing if it can only be a reference.
	Written Form
	// IDs gives those that can be written, for the Form ID. Of says whose besides, which each account has its own of.
	IDs func() []string
	Of  manifest.Kind
	// Refs are the kinds of value that a reference can be to, where this kind is wanted. A choice has to have no other values
	// than are wanted.
	Refs []manifest.Kind
}

// Form is how a value is written in a step.
type Form string

// The forms.
const (
	FormText   Form = "text"
	FormNumber Form = "number"
	FormYesNo  Form = "yesNo"  // true or false
	FormChoice Form = "choice" // one of the texts that the module or the action has for it
	FormID     Form = "id"
	FormAny    Form = "any" // a text, a number, true or false, or an ID
)

// ReservedNames are those that no argument or value of a rule's own can have, as the timer module or setTimer has them itself.
var ReservedNames = []string{"thread", "at", "by"}

// IsOwnName says whether a rule can choose this name for an argument or a value of its own.
func IsOwnName(name string) bool {
	return manifest.IsKey(name) && !slices.Contains(ReservedNames, name)
}

// NewThread is the ID that stands for a thread that isn't there yet.
const NewThread = "new"

var (
	whetherIsThere = []string{"exists", "missing"}
	sameOrNot      = append([]string{"is", "isNot"}, whetherIsThere...)
)

// Kinds are all that a value or an argument can be.
var Kinds = []Kind{
	{Kind: manifest.Message, Compare: sameOrNot, Refs: []manifest.Kind{manifest.Message}},
	{Kind: manifest.Thread, Compare: sameOrNot, Written: FormID, IDs: none, Of: manifest.Thread, Refs: []manifest.Kind{manifest.Thread}},
	{Kind: threadToJoin, Written: FormID, IDs: func() []string { return []string{NewThread} }, Of: manifest.Thread, Refs: []manifest.Kind{manifest.Thread}},
	{Kind: manifest.Place, Compare: sameOrNot, Written: FormID, IDs: idsOf(labels.IsPlace), Refs: []manifest.Kind{manifest.Place, AValue}},
	{Kind: aLabel, Written: FormID, IDs: idsOf(labels.IsByHand), Of: aLabel, Refs: []manifest.Kind{aLabel, AValue}},
	{
		Kind: manifest.Labels, ListOf: aLabel, Compare: append([]string{"contains", "containsNot"}, whetherIsThere...),
		Refs: []manifest.Kind{manifest.Labels},
	},
	{
		Kind: manifest.Text, Written: FormText, Refs: []manifest.Kind{manifest.Text, AValue},
		Compare: append([]string{"is", "isNot", "contains", "containsNot", "startsWith", "endsWith"}, whetherIsThere...),
	},
	{
		Kind: manifest.Texts, ListOf: manifest.Text, Refs: []manifest.Kind{manifest.Texts},
		Compare: append([]string{"contains", "containsNot", "startsWith", "endsWith"}, whetherIsThere...),
	},
	{Kind: manifest.AddressOrList, Written: FormText, Refs: []manifest.Kind{manifest.Text, manifest.Texts, AValue}},
	{
		Kind: manifest.Number, Written: FormNumber, Refs: []manifest.Kind{manifest.Number, AValue},
		Compare: append([]string{"is", "isNot", "atLeast"}, whetherIsThere...),
	},
	{Kind: manifest.YesNo, Compare: sameOrNot, Written: FormYesNo, Refs: []manifest.Kind{manifest.YesNo, AValue}},
	{Kind: manifest.Choice, Compare: sameOrNot, Written: FormChoice, Refs: []manifest.Kind{manifest.Choice, AValue}},
	{Kind: manifest.About, Compare: whetherIsThere, Refs: []manifest.Kind{manifest.About}},
	{Kind: manifest.Moment, Compare: whetherIsThere, Refs: []manifest.Kind{manifest.Moment}},
	{
		Kind: AValue, Written: FormAny, IDs: idsOf(func(id string) bool { return labels.IsPlace(id) || labels.IsByHand(id) }), Of: aLabel,
		Compare: []string{"is", "isNot", "contains", "containsNot", "startsWith", "endsWith", "atLeast", "exists", "missing"},
		Refs:    []manifest.Kind{manifest.Text, manifest.Number, manifest.YesNo, manifest.Choice, manifest.Place, aLabel, AValue},
	},
}

func none() []string { return nil }

// idsOf gives those of core's own labels that are so.
func idsOf(is func(id string) bool) func() []string {
	return func() []string {
		var ids []string
		for _, l := range labels.BuiltIn {
			if is(l.ID) {
				ids = append(ids, l.ID)
			}
		}
		return ids
	}
}

func kindOf(kind manifest.Kind) Kind {
	return Kinds[slices.IndexFunc(Kinds, func(k Kind) bool { return k.Kind == kind })] // a test has every kind
}

// isOwnID says whether an ID is written as those of the account's own threads or labels are.
func isOwnID(of manifest.Kind, id string) bool {
	return of == manifest.Thread && isThreadID(id) || of == aLabel && ownlabels.IsID(id)
}

//go:embed parts.json
var partsJSON []byte

// Phrases are the names and explanations of all the above, by language, and then by what they are for. Nobody may change them.
// The names of core's own labels aren't here, as the package words has them.
var Phrases = sync.OnceValues(func() (map[string]map[string]string, error) {
	var found map[string]map[string]string
	if json.Unmarshal(partsJSON, &found) != nil {
		return nil, errors.New("the phrases for rules can't be read") // the tests read the same file
	}
	return found, nil
})
