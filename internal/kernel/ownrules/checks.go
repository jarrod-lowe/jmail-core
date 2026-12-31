package ownrules

import (
	"encoding/json/v2"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/jmail-core/contract"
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
	empty             = "empty"
	malformed         = "malformed"
	missing           = "missing"
	needsReference    = "needsReference"
	needsTimer        = "needsTimer"
	notCurrent        = "notCurrent"
	notThere          = "notThere"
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

	SenderKind Kind = "senderKind" // one of a few texts, so it can be written, and compared only as a whole

	ThreadToJoin  Kind = "threadToJoin"  // a thread, or a new one
	PlaceToMoveTo Kind = "placeToMoveTo" // the ID of a place, and not a value, as that could be one that needs a timer
)

var holds = map[Kind]Kind{Labels: Label, Texts: Text} // what each list does

// Does is what a module or an action takes and gives. It needs all that it Takes, and at least one of AnyOf, if it has those.
type Does struct {
	Takes, AnyOf, Gives map[string]Kind
}

// Modules and Actions are those that there are. The package intake has their code, and a test there that these are right.
var (
	Modules = map[string]Does{
		"message": {Takes: map[string]Kind{"message": Message}, Gives: map[string]Kind{
			"incoming": YesNo, "suspect": YesNo, "automatic": YesNo, "senderKind": SenderKind, "subject": Text, "from": Text, "domains": Texts,
			"claimedFrom": Text, "claimedDomains": Texts, "to": Texts, "toCount": Number, "thread": Thread,
		}},
		"findThread": {Takes: map[string]Kind{"message": Message}, Gives: map[string]Kind{
			"thread": Thread, "inSpam": Thread, "youWrote": YesNo,
		}},
		"thread": {Takes: map[string]Kind{"thread": Thread}, Gives: map[string]Kind{
			"id":    Thread,
			"place": Place, "labels": Labels, "hasUnread": YesNo, "onlyFrom": Text,
		}},
	}
	Actions = map[string]Does{
		"joinThread": {
			Takes: map[string]Kind{"message": Message, "thread": ThreadToJoin}, Gives: map[string]Kind{"thread": Thread},
		},
		"moveThread":    {Takes: map[string]Kind{"thread": Thread, "place": PlaceToMoveTo}},
		"labelThread":   {Takes: map[string]Kind{"thread": Thread, "label": Label}},
		"unlabelThread": {Takes: map[string]Kind{"thread": Thread, "label": Label}},
		"setMessage":    {Takes: map[string]Kind{"message": Message}, AnyOf: map[string]Kind{"read": YesNo, "senderKind": SenderKind}},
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
	gives map[string]map[string]Kind // the values that the steps so far give. One that is unknown itself has nil
	found []Mistake
}

func (c *checker) add(at, why string) { c.found = append(c.found, Mistake{at, why}) }

// mistakes gives all that is written wrongly in a rule. It leaves alone what is clear but does nothing, or too much, as that is
// up to whoever makes the rule. A rule may also name a label that isn't there. It has a Problem then, and doesn't run.
func mistakes(r Rule) []Mistake {
	c := &checker{}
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
	for i, s := range steps {
		at := "/steps/" + strconv.Itoa(i)
		if !hasOneForm(s) {
			c.add(at, malformed)
			continue
		}
		switch {
		case s.Run != "":
			c.does(at, "run", s.Run, s.Args, Modules, unknownModule)
		case s.If != nil:
			c.condition(at+"/if", s.If)
		case s.Do != "":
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
		wanted, takes := what.Takes[arg]
		if !takes {
			wanted, takes = what.AnyOf[arg]
		}
		if takes {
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
	isOne := func(arg string) bool { _, has := args[arg]; return has }
	if len(what.AnyOf) > 0 && !slices.ContainsFunc(slices.Collect(maps.Keys(what.AnyOf)), isOne) {
		c.add(at+"/args", missing)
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
		c.value(at+"/2/"+strconv.Itoa(i), written, one)
	}
}

// value checks that what is written in a step is of the kind that is wanted there. If that isn't known, any will do.
func (c *checker) value(at string, written any, wanted Kind) {
	var got Kind
	switch v := written.(type) {
	case string:
		if wanted == SenderKind {
			if !IsSenderKind(v) {
				c.add(at, notThere)
			}
			return
		}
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
	case Message:
		c.add(at, needsReference)
	case Thread, ThreadToJoin:
		// It isn't checked that the thread is there. If not, no message joins it, and the rules below decide.
		if !isThreadID(id) && (wanted == Thread || id != "new") {
			c.add(at, malformed)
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
		if !labels.IsByHand(id) && !ownlabels.IsID(id) {
			c.add(at, notThere)
		}
	default:
		c.add(at, wrongKind)
	}
}

// IsSenderKind says whether this is one of the kinds of sender that there are.
func IsSenderKind(kind string) bool {
	return slices.Contains([]contract.SenderKind{
		contract.SenderPerson, contract.SenderOrganisation, contract.SenderBulk, contract.SenderNotification, contract.SenderUnknown,
	}, contract.SenderKind(kind))
}

// isThreadID says whether this is written as the ID of a thread is, which is rand.Text in small letters.
func isThreadID(id string) bool {
	return len(id) == 26 && strings.Trim(id, "abcdefghijklmnopqrstuvwxyz234567") == ""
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
