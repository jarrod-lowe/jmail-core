// Package rules has the engine that runs rules, and the rules that core has itself. "Rules" in RULES.md describes both.
//
// This file is the engine, and it stays very simple (the owner, 2026-12-31). It reads steps from the top. What a step
// asks for, and what its values mean, is the caller's affair. So a new thing that a rule can do is never a change here.
package rules

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"unicode"
)

// Rule is a list of steps, as it is stored.
type Rule struct {
	ID          string `json:"id"`
	When        string `json:"when"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Steps       []Step `json:"steps"`
}

// Step has only one of these, and Args if it is a Run or a Do.
type Step struct {
	Run  string         `json:"run"`
	If   []any          `json:"if"`
	Do   string         `json:"do"`
	Stop bool           `json:"stop"`
	Args map[string]any `json:"args"`
}

// ID is a value that names something. It is never the same as text, whatever the text is.
type ID string

// Values are what something gave, by name. One that is missing isn't there, or is nil. Each is text, an ID, a
// number as a float64, true or false, or a list of those, as []any.
type Values map[string]any

// Func does what a step of a rule names, with its arguments, and gives values to the steps below it. It is only called
// if none of the arguments is missing.
type Func func(rule, name string, args Values) (Values, error)

// ErrUnknown is the error for something in a rule that nothing here knows. It ends that rule, and the next one runs.
var ErrUnknown = errors.New("a rule has something unknown in it")

// Run runs the rules from the top, until one stops. Any error of run or do but ErrUnknown ends it too, and is given back.
func Run(ctx context.Context, rules []Rule, trigger Values, run, do Func) error {
	for _, r := range rules {
		stop, err := r.run(trigger, run, do)
		if errors.Is(err, ErrUnknown) {
			slog.ErrorContext(ctx, "a rule has something unknown in it, and ended there", "rule", r.ID)
			continue
		}
		if err != nil || stop {
			return err
		}
	}
	return nil
}

func (r Rule) run(trigger Values, run, do Func) (stop bool, err error) {
	known := known{"trigger": trigger}
	for _, s := range r.Steps {
		switch {
		case s.Run != "":
			known[s.Run], err = known.call(run, r.ID, s.Run, s.Args)
		case s.Do != "":
			known[s.Do], err = known.call(do, r.ID, s.Do, s.Args)
		case s.If != nil:
			var holds bool
			if holds, err = known.holds(s.If); err == nil && !holds {
				return false, nil
			}
		case s.Stop:
			return true, nil
		default:
			err = ErrUnknown
		}
		if err != nil {
			return false, err
		}
	}
	return false, nil
}

// known are the values that the steps so far gave, by the name of what gave them.
type known map[string]Values

func (k known) call(f Func, rule, name string, args map[string]any) (Values, error) {
	values := Values{}
	for arg, written := range args {
		value, err := k.value(written)
		if err != nil || value == nil {
			return nil, err
		}
		values[arg] = value
	}
	return f(rule, name, values)
}

// value is what is written in a rule: a reference to a known value, an ID, or itself.
func (k known) value(written any) (any, error) {
	switch v := written.(type) {
	case string, bool, float64:
		return v, nil
	case map[string]any:
		if ref, ok := v["ref"].(string); ok {
			return k.find(ref), nil
		}
		if id, ok := v["id"].(string); ok {
			return ID(id), nil
		}
	}
	return nil, ErrUnknown
}

func (k known) find(ref string) any {
	from, name, _ := strings.Cut(ref, ".")
	return k[from][name]
}

// holds says whether a condition does. It is a reference, how to compare it, and what with, any one of which is enough.
func (k known) holds(condition []any) (bool, error) {
	var ref, how string
	var with []any
	if len(condition) >= 2 {
		ref, _ = condition[0].(string)
		how, _ = condition[1].(string)
	}
	if len(condition) == 3 {
		with, _ = condition[2].([]any)
	}
	found, one, unknown := k.find(ref), false, false
	compare := comparisons[how]
	if compare == nil {
		switch how {
		case "exists":
			return found != nil, nil
		case "missing":
			return found == nil, nil
		}
		return false, ErrUnknown
	}
	for _, written := range with {
		value, err := k.value(written)
		if err != nil {
			return false, err
		}
		unknown = unknown || value == nil || value == ""
		one = one || value != nil && compare(found, value)
	}
	switch how {
	case "isNot":
		return !one, nil
	case "containsNot":
		// It is for exceptions. So it doesn't hold if there is anything that can't be told.
		return !one && !unknown && canContain(found), nil
	}
	return one, nil
}

// comparisons say whether a value that was found is as one that is written in a rule. Those that end in Not are turned round
// above. "Conditions" in RULES.md describes them.
var comparisons = map[string]func(found, value any) bool{
	"is": same, "isNot": same, "contains": contains, "containsNot": contains, "atLeast": atLeast,
	"startsWith": atAnEnd(strings.HasPrefix), "endsWith": atAnEnd(strings.HasSuffix),
}

func same(a, b any) bool {
	switch x := a.(type) {
	case []any: // lists can't be compared with ==
		return false
	case string:
		y, ok := b.(string)
		return ok && strings.EqualFold(x, y)
	}
	return a == b
}

// contains is about a whole item of a list, or a part of a text. Every text has an empty one in it, so that is never enough.
func contains(found, value any) bool {
	if list, ok := found.([]any); ok {
		return slices.ContainsFunc(list, func(one any) bool { return same(one, value) })
	}
	x, ok1 := found.(string)
	y, ok2 := value.(string)
	return ok1 && ok2 && y != "" && strings.Contains(fold(x), fold(y))
}

func canContain(found any) bool {
	switch found.(type) {
	case string, []any:
		return true
	}
	return false
}

func atLeast(found, value any) bool {
	x, ok1 := found.(float64)
	y, ok2 := value.(float64)
	return ok1 && ok2 && x >= y
}

// atAnEnd compares the start or the end of a text, or of any in a list, less the spaces around it. Every text starts with an
// empty one too.
func atAnEnd(has func(text, part string) bool) func(found, value any) bool {
	return func(found, value any) bool {
		list, ok := found.([]any)
		if !ok {
			list = []any{found}
		}
		part, _ := value.(string)
		part = fold(strings.TrimSpace(part))
		return part != "" && slices.ContainsFunc(list, func(one any) bool {
			text, ok := one.(string)
			return ok && has(fold(strings.TrimSpace(text)), part)
		})
	}
}

// fold gives the same for two texts that strings.EqualFold says are the same: for each character, the first of those that
// differ from it only in capitals.
func fold(text string) string {
	return strings.Map(func(r rune) rune {
		next := unicode.SimpleFold(r)
		for next > r {
			r, next = next, unicode.SimpleFold(next)
		}
		return next
	}, text)
}
