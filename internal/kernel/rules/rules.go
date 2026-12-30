// Package rules has the engine that runs rules, and the rules that core has itself. "Rules" in RULES.md describes both.
//
// This file is the engine, and it stays very simple (the owner, 2026-12-31). It reads steps from the top. What a step
// asks for, and what its values mean, is the caller's affair. So a new thing that a rule can do is never a change here.
package rules

import (
	"context"
	"errors"
	"log/slog"
	"strings"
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

// Values are what something gave, by name. One that is missing isn't there, or is nil. Each can be compared with ==.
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
	found, one := k.find(ref), false
	for _, written := range with {
		value, err := k.value(written)
		if err != nil {
			return false, err
		}
		one = one || value != nil && same(found, value)
	}
	switch how {
	case "is":
		return one, nil
	case "isNot":
		return !one, nil
	case "exists":
		return found != nil, nil
	case "missing":
		return found == nil, nil
	}
	return false, ErrUnknown
}

func same(a, b any) bool {
	x, ok1 := a.(string)
	y, ok2 := b.(string)
	return a == b || ok1 && ok2 && strings.EqualFold(x, y)
}
