package ownrules

import (
	"encoding/json/v2"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
)

// This file has what a rule is refused for when it is saved. "Checks when saving" in RULES.md describes it. The engine relies
// on none of it to be safe.

// Mistake is one thing that is wrong with a rule.
type Mistake struct {
	At  string // where it is in the rule, as a JSON Pointer
	Why string // one of the codes below. "Errors" in PROTOCOL.md says what each means
}

// Refused is the error for a rule that has mistakes. It has all of them, and its text has none, so it can be logged.
type Refused struct{ Mistakes []Mistake }

func (*Refused) Error() string { return "the rule has mistakes" }

// The codes. A client has its own words for them.
const (
	afterStop         = "afterStop"
	beforeAnyIf       = "beforeAnyIf"
	empty             = "empty"
	malformed         = "malformed"
	missing           = "missing"
	needsReference    = "needsReference"
	needsTimer        = "needsTimer"
	notCurrent        = "notCurrent"
	notThere          = "notThere"
	onlyFirstCounts   = "onlyFirstCounts"
	reserved          = "reserved"
	tooLong           = "tooLong"
	tooMany           = "tooMany"
	unknownAction     = "unknownAction"
	unknownArgument   = "unknownArgument"
	unknownComparison = "unknownComparison"
	unknownEvent      = "unknownEvent"
	unknownModule     = "unknownModule"
	unknownValue      = "unknownValue"
	wrongKind         = "wrongKind"
)

const (
	longestText = 500    // characters in a text that is written in a step
	mostValues  = 20     // in an if
	mostBytes   = 10_000 // of a rule as JSON, as the rules are read for each message that comes in
)

// Kind is what a value is, or what an argument takes.
type Kind string

// The kinds. An argument takes a value of its own kind, but for the two at the end, which no value has.
const (
	Message Kind = "message"
	Thread  Kind = "thread"
	Place   Kind = "place"
	Label   Kind = "label"
	Labels  Kind = "labels" // a list of them
	Text    Kind = "text"   // addresses too
	Texts   Kind = "texts"  // a list of them
	Number  Kind = "number"
	YesNo   Kind = "yesNo"

	ThreadToJoin  Kind = "threadToJoin"  // a thread, or a new one
	PlaceToMoveTo Kind = "placeToMoveTo" // the ID of a place, and not a value, as that could be one that needs a timer
)

var holds = map[Kind]Kind{Labels: Label, Texts: Text} // what each list does

// Does is what a module or an action takes and gives. It needs all that it takes, so far.
type Does struct {
	Takes, Gives map[string]Kind
	Once         bool // whether a rule can do it only once, as only the first counts
}

// Modules and Actions are those that there are. The package intake has their code, and a test there that these are right.
var (
	Modules = map[string]Does{
		"message": {Takes: map[string]Kind{"message": Message}, Gives: map[string]Kind{
			"incoming": YesNo, "suspect": YesNo, "automatic": YesNo, "subject": Text, "from": Text, "domains": Texts,
			"claimedFrom": Text, "claimedDomains": Texts, "to": Texts, "toCount": Number, "thread": Thread,
		}},
		"findThread": {Takes: map[string]Kind{"message": Message}, Gives: map[string]Kind{
			"thread": Thread, "inSpam": Thread, "youWrote": YesNo,
		}},
		"thread": {Takes: map[string]Kind{"thread": Thread}, Gives: map[string]Kind{
			"place": Place, "labels": Labels, "hasUnread": YesNo, "onlyFrom": Text,
		}},
	}
	Actions = map[string]Does{
		"joinThread": {
			Takes: map[string]Kind{"message": Message, "thread": ThreadToJoin}, Gives: map[string]Kind{"thread": Thread}, Once: true,
		},
		"moveThread":    {Takes: map[string]Kind{"thread": Thread, "place": PlaceToMoveTo}, Once: true},
		"labelThread":   {Takes: map[string]Kind{"thread": Thread, "label": Label}},
		"unlabelThread": {Takes: map[string]Kind{"thread": Thread, "label": Label}},
		"setMessage":    {Takes: map[string]Kind{"message": Message, "read": YesNo}, Once: true},
	}
	// events are what each trigger gives.
	events = map[string]map[string]Kind{Arrives: {"message": Message}}
)

// comparisons say what each can compare: one value, or a list by what it holds.
var comparisons = map[string]func(kind Kind, isList bool) bool{
	"is": oneOnly, "isNot": oneOnly,
	"contains": textOrList, "containsNot": textOrList,
	"startsWith": texts, "endsWith": texts,
	"atLeast": func(kind Kind, isList bool) bool { return kind == Number && !isList },
}

func oneOnly(_ Kind, isList bool) bool       { return !isList }
func textOrList(kind Kind, isList bool) bool { return kind == Text || isList }
func texts(kind Kind, _ bool) bool           { return kind == Text }

// checker looks for the mistakes in one rule.
type checker struct {
	labels map[string]ownlabels.Label // those of the account that the rule names, by their IDs
	gives  map[string]map[string]Kind // the values that the steps so far give. One that is unknown itself has nil
	found  []Mistake
}

func (c *checker) add(at, why string) { c.found = append(c.found, Mistake{at, why}) }

// mistakes gives all that is wrong with a rule that somebody wants to save. The labels are those that it names.
func mistakes(r Rule, own map[string]ownlabels.Label) []Mistake {
	c := &checker{labels: own}
	if isReserved(r.ID) {
		c.add("/id", reserved)
	}
	if strings.TrimSpace(r.Name) == "" {
		c.add("/name", empty)
	}
	if data, err := json.Marshal(r); err != nil {
		c.add("", malformed)
	} else if len(data) > mostBytes {
		c.add("", tooLong)
	}
	event, there := events[r.When]
	if !there {
		c.add("/when", unknownEvent) // so nothing says what its steps can use
		return c.found
	}
	c.gives = map[string]map[string]Kind{"trigger": event}
	c.steps(r.Steps)
	return c.found
}

// isReserved says whether an ID could be mistaken for something else where core says who did something, or is that of a rule
// of core's own.
func isReserved(id string) bool {
	return slices.Contains([]string{"you", "core", "true", "false"}, id) ||
		slices.ContainsFunc(rules.After, func(r rules.Rule) bool { return r.ID == id })
}

func (c *checker) steps(steps []Step) {
	compared, done := false, map[string]bool{}
	for i, s := range steps {
		at := "/steps/" + strconv.Itoa(i)
		if i > 0 && steps[i-1].Stop {
			c.add(at, afterStop)
		}
		if !hasOneForm(s) {
			c.add(at, malformed)
			continue
		}
		switch {
		case s.Run != "":
			c.does(at, "run", s.Run, s.Args, Modules, unknownModule)
		case s.If != nil:
			c.condition(at+"/if", s.If)
			compared = true
		case s.Do != "":
			if !compared {
				c.add(at+"/do", beforeAnyIf)
			}
			if done[s.Do] && Actions[s.Do].Once {
				c.add(at+"/do", onlyFirstCounts)
			}
			done[s.Do] = true
			c.does(at, "do", s.Do, s.Args, Actions, unknownAction)
		}
	}
}

func hasOneForm(s Step) bool {
	forms := 0
	for _, has := range []bool{s.Run != "", s.If != nil, s.Do != "", s.Stop} {
		if has {
			forms++
		}
	}
	return forms == 1 && (s.Args == nil || s.Run != "" || s.Do != "")
}

// does checks a step that runs a module or takes an action.
func (c *checker) does(at, form, name string, args map[string]any, all map[string]Does, unknown string) {
	what, there := all[name]
	if !there {
		c.gives[name] = nil
		c.add(at+"/"+form, unknown)
		return
	}
	for _, arg := range slices.Sorted(maps.Keys(args)) {
		place := at + "/args/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(arg)
		if wanted, takes := what.Takes[arg]; takes {
			c.value(place, args[arg], wanted)
		} else {
			c.add(place, unknownArgument)
		}
	}
	for _, arg := range slices.Sorted(maps.Keys(what.Takes)) {
		if _, has := args[arg]; !has {
			c.add(at+"/args/"+arg, missing)
		}
	}
	// Only the steps below can use what it gives, and not its own arguments.
	c.gives[name] = what.Gives
	if what.Gives == nil {
		c.gives[name] = map[string]Kind{}
	}
}

// condition checks an if: a reference, how to compare it, and what with.
func (c *checker) condition(at string, parts []any) {
	var ref, how string
	var isText1, isText2 bool
	if len(parts) >= 2 {
		ref, isText1 = parts[0].(string)
		how, isText2 = parts[1].(string)
	}
	if !isText1 || !isText2 || len(parts) > 3 {
		c.add(at, malformed)
		return
	}
	kind := c.kindOf(at+"/0", ref)
	if how == "exists" || how == "missing" {
		if len(parts) > 2 {
			c.add(at+"/2", malformed)
		}
		return
	}
	one, isList := holds[kind]
	if !isList {
		one = kind
	}
	can := comparisons[how]
	switch {
	case can == nil:
		c.add(at+"/1", unknownComparison)
	case kind != "" && !can(one, isList):
		c.add(at+"/1", wrongKind)
		one = "" // so what is wrong is only said once
	}
	if len(parts) < 3 {
		c.add(at+"/2", missing)
		return
	}
	with, ok := parts[2].([]any)
	switch {
	case !ok:
		c.add(at+"/2", malformed)
	case len(with) == 0:
		c.add(at+"/2", empty)
	case len(with) > mostValues:
		c.add(at+"/2", tooMany)
	}
	for i, written := range with {
		place := at + "/2/" + strconv.Itoa(i)
		c.value(place, written, one)
		if text, ok := written.(string); ok && isEmpty(how, text) {
			c.add(place, empty)
		}
	}
}

// isEmpty says whether a text is never enough for a comparison, as every text has it in it.
func isEmpty(how, text string) bool {
	switch how {
	case "contains", "containsNot":
		return text == ""
	case "startsWith", "endsWith": // they ignore the spaces around it
		return strings.TrimSpace(text) == ""
	}
	return false
}

// value checks that what is written in a step is of the kind that is wanted there. If that isn't known, any will do.
func (c *checker) value(at string, written any, wanted Kind) {
	var got Kind
	switch v := written.(type) {
	case string:
		if utf8.RuneCountInString(v) > longestText {
			c.add(at, tooLong)
		}
		got = Text
	case float64:
		got = Number
	case bool:
		got = YesNo
	case map[string]any:
		ref, isRef := v["ref"].(string)
		id, isID := v["id"].(string)
		switch {
		case len(v) != 1 || !isRef && !isID:
			c.add(at, malformed)
			return
		case isID:
			c.id(at, id, wanted)
			return
		}
		if got = c.kindOf(at, ref); got == Thread && wanted == ThreadToJoin {
			return
		}
	default:
		c.add(at, malformed)
		return
	}
	if got != "" && wanted != "" && got != wanted {
		c.add(at, wrongKind)
	}
}

// id checks the ID of something that whoever made the rule picked. It doesn't say what it is the ID of, so what is wanted does.
func (c *checker) id(at, id string, wanted Kind) {
	switch wanted {
	case "":
	case Message, Thread:
		c.add(at, needsReference)
	case ThreadToJoin: // one that somebody picked comes in step 6.18
		if id != "new" {
			c.add(at, needsReference)
		}
	case Place:
		if !labels.IsPlace(id) {
			c.add(at, notThere)
		}
	case PlaceToMoveTo:
		if !labels.IsPlace(id) {
			c.add(at, notThere)
		} else if !labels.IsPlaceByHand(id) { // no rule can set a timer until step 6.12
			c.add(at, needsTimer)
		}
	case Label:
		if !labels.IsByHand(id) && !isThere(c.labels, id) {
			c.add(at, notThere)
		}
	default:
		c.add(at, wrongKind)
	}
}

// kindOf gives the kind of a value that a step above gives, or nothing if that can't be told.
func (c *checker) kindOf(at, ref string) Kind {
	from, name, _ := strings.Cut(ref, ".")
	values, above := c.gives[from]
	if above && values == nil { // it is unknown itself, which was said there
		return ""
	}
	kind := values[name]
	if kind == "" {
		c.add(at, unknownValue)
	}
	return kind
}

func isThere(own map[string]ownlabels.Label, id string) bool {
	label, found := own[id]
	return found && label.Deleted.IsZero()
}

// labelsIn gives the IDs of the account's own labels that these rules name, each once. It needs no more than the ID, as those
// of nothing else start like that.
func labelsIn(all ...Rule) []string {
	var ids []string
	add := func(written any) {
		value, _ := written.(map[string]any)
		if id, _ := value["id"].(string); ownlabels.IsID(id) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, r := range all {
		for _, s := range r.Steps {
			for _, arg := range slices.Sorted(maps.Keys(s.Args)) {
				add(s.Args[arg])
			}
			if len(s.If) == 3 {
				with, _ := s.If[2].([]any)
				for _, one := range with {
					add(one)
				}
			}
		}
	}
	return ids
}
