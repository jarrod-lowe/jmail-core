package ownrules

import (
	"encoding/json/v2"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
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

// checker looks for the mistakes in one rule.
type checker struct {
	event   Event
	modules []Does                         // all that there are
	gives   map[string][]manifest.Variable // the values that the steps so far give. One that is unknown itself has nil
	own     map[string]bool                // which of those give values under names of a rule's own too
	found   []Mistake
}

func (c *checker) add(at, why string) { c.found = append(c.found, Mistake{at, why}) }

// mistakes gives all that is written wrongly in a rule. It leaves alone what is clear but does nothing, or too much, as that is
// up to whoever makes the rule. These are the types of message that registered. A rule may also name a label that isn't there. It has a Problem then, and doesn't run.
func mistakes(r Rule, types ...contract.Manifest) []Mistake {
	c := &checker{}
	if isReserved(r.ID) {
		c.add("/id", reserved)
	}
	if strings.TrimSpace(r.Name) == "" {
		c.add("/name", empty)
	}
	if data, err := json.Marshal(r); err != nil {
		c.add("", malformed)
	} else if len(data) > MaxBytes {
		c.add("", tooLong)
	}
	var events []Event
	c.modules, events = PartsWith(types)
	event, there := eventIn(events, r.When)
	if !there {
		c.add("/when", unknownEvent) // so nothing says what its steps can use
		return c.found
	}
	c.event, c.gives, c.own = event, map[string][]manifest.Variable{Trigger: event.Gives}, map[string]bool{}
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
			c.does(at, "run", s.Run, s.Args, c.modules, c.event.Modules, unknownModule)
		case s.If != nil:
			c.condition(at+"/if", s.If)
		case s.Do != "":
			c.does(at, "do", s.Do, s.Args, Actions, c.event.Actions, unknownAction)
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

// does checks a step that runs a module or takes an action. One that isn't for the event is as one that there isn't.
func (c *checker) does(at, form, name string, args map[string]any, all []Does, forEvent []string, unknown string) {
	what, there := doesOf(all, name)
	if !there || !slices.Contains(forEvent, name) {
		c.gives[name] = nil
		c.add(at+"/"+form, unknown)
		return
	}
	own := 0
	for _, arg := range slices.Sorted(maps.Keys(args)) {
		place := at + "/args/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(arg)
		i := slices.IndexFunc(what.Takes, func(a manifest.Arg) bool { return a.Key == arg })
		switch {
		case i >= 0:
			c.value(place, args[arg], what.Takes[i].Type)
			continue
		case what.TakesOwn == 0:
			c.add(place, unknownArgument)
			continue
		case slices.Contains(ReservedNames, arg):
			c.add(place, reserved)
		case !IsOwnName(arg):
			c.add(place, malformed)
		}
		own++
		c.value(place, args[arg], manifest.Type{Kind: AValue})
	}
	if own > what.TakesOwn {
		c.add(at+"/args", tooMany)
	}
	if what.TakesOwn > 0 && lists.TextsIn(args) > lists.MaxTimerTexts {
		c.add(at+"/args", tooLong)
	}
	hasAny := false
	for _, arg := range what.Takes {
		_, has := args[arg.Key]
		if arg.Needed && !has {
			c.add(at+"/args/"+arg.Key, missing)
		}
		hasAny = hasAny || has && !arg.Needed
	}
	if what.NeedsAny && !hasAny {
		c.add(at+"/args", missing)
	}
	// Only the steps below can use what it gives, and not its own arguments.
	c.gives[name], c.own[name] = append([]manifest.Variable{}, what.Gives...), what.GivesOwn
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
	one := c.typeOf(at+"/0", ref)
	i := slices.IndexFunc(Comparisons, func(c Comparison) bool { return c.Name == how })
	if i >= 0 && !Comparisons[i].TakesValues { // every value is there or isn't, whatever its kind
		if len(parts) > 2 {
			c.add(at+"/2", malformed)
		}
		return
	}
	isKnown := one.Kind != ""
	var kind Kind
	if isKnown {
		if kind = kindOf(one.Kind); kind.ListOf != "" {
			one = manifest.Type{Kind: kind.ListOf}
		}
	}
	switch {
	case i < 0:
		c.add(at+"/1", unknownComparison)
	case isKnown && !slices.Contains(kind.Compare, how):
		c.add(at+"/1", wrongKind)
		one = manifest.Type{} // so what is wrong is only said once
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
	case len(with) > MaxValues:
		c.add(at+"/2", tooMany)
	}
	for i, written := range with {
		c.value(at+"/2/"+strconv.Itoa(i), written, one)
	}
}

// value checks that what is written in a step is of the kind that is wanted there. If that isn't known, any will do.
func (c *checker) value(at string, written any, wanted manifest.Type) {
	var form Form
	switch v := written.(type) {
	case string:
		if wanted.Kind == manifest.Choice {
			if !slices.Contains(wanted.Values, v) {
				c.add(at, notThere)
			}
			return
		}
		if utf8.RuneCountInString(v) > MaxText {
			c.add(at, tooLong)
		}
		form = FormText
	case float64:
		if wanted.Kind == AValue && !lists.CanKeep(v) {
			c.add(at, wrongKind)
		}
		form = FormNumber
	case bool:
		form = FormYesNo
	case map[string]any:
		ref, isRef := v["ref"].(string)
		id, isID := v["id"].(string)
		switch {
		case len(v) != 1 || !isRef && !isID:
			c.add(at, malformed)
		case isID:
			c.id(at, id, wanted.Kind)
		default:
			c.ref(at, ref, wanted)
		}
		return
	default:
		c.add(at, malformed)
		return
	}
	if wanted.Kind != "" && !slices.Contains([]Form{form, FormAny}, kindOf(wanted.Kind).Written) {
		c.add(at, wrongKind)
	}
}

// ref checks a reference to a value.
func (c *checker) ref(at, ref string, wanted manifest.Type) {
	got := c.typeOf(at, ref)
	if got.Kind == "" || wanted.Kind == "" {
		return
	}
	// A choice can be used for another only if that has all that it can be.
	other := func(value string) bool { return !slices.Contains(wanted.Values, value) }
	if !slices.Contains(kindOf(wanted.Kind).Refs, got.Kind) || wanted.Kind == manifest.Choice && slices.ContainsFunc(got.Values, other) {
		c.add(at, wrongKind)
	}
}

// id checks the ID of something that whoever made the rule picked. It doesn't say what it is the ID of, so what is wanted does.
// It isn't checked that a thread or a label of the account's own is there.
func (c *checker) id(at, id string, wanted manifest.Kind) {
	if wanted == "" {
		return
	}
	kind := kindOf(wanted)
	switch {
	case wanted == manifest.Message:
		c.add(at, needsReference)
	case kind.Written != FormID && kind.Written != FormAny:
		c.add(at, wrongKind)
	case wanted == AValue && !lists.CanKeep(rules.ID(id)):
		c.add(at, notThere)
	case slices.Contains(kind.IDs(), id) || isOwnID(kind.Of, id):
	case kind.Of == manifest.Thread:
		c.add(at, malformed)
	default:
		c.add(at, notThere)
	}
}

// isThreadID says whether this is written as the ID of a thread is, which is rand.Text in small letters.
func isThreadID(id string) bool {
	return len(id) == 26 && strings.Trim(id, "abcdefghijklmnopqrstuvwxyz234567") == ""
}

// typeOf gives what a value that a step above gives can be, or nothing if that can't be told.
func (c *checker) typeOf(at, ref string) manifest.Type {
	from, name, _ := strings.Cut(ref, ".")
	values, above := c.gives[from]
	if above && values == nil { // it is unknown itself, which was said there
		return manifest.Type{}
	}
	i := slices.IndexFunc(values, func(v manifest.Variable) bool { return v.Key == name })
	if i < 0 && c.own[from] && IsOwnName(name) { // whether anything sets it is up to other rules
		return manifest.Type{Kind: AValue}
	}
	if i < 0 {
		c.add(at, unknownValue)
		return manifest.Type{}
	}
	return values[i].Type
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
