package api

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
)

// idOf is how an ID is written among the values of a timer, as it is in a rule.
type idOf struct {
	ID string `json:"id"`
}

// timerOf gives a thread's timer as a client has it, or nil if it has none.
func timerOf(t *lists.Timer) *api.Timer {
	if t == nil {
		return nil
	}
	values := api.TimerValues{}
	for name, value := range t.Values {
		if id, ok := value.(rules.ID); ok {
			value = idOf{string(id)}
		}
		if written, err := json.Marshal(value); err == nil { // all that a timer can keep can be written
			values[name] = written
		}
	}
	return &api.Timer{At: t.At, By: t.By, Values: values}
}

// timerIn reads the timer that a person wants, and gives the places in it where something is wrong, as JSON Pointers.
func timerIn(wanted api.NewTimer, now time.Time) (timer *lists.Timer, wrong []string) {
	if !lists.CanBeAt(wanted.At, now) {
		wrong = append(wrong, "/at")
	}
	values := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(wanted.Values)) {
		value, ok := valueIn(wanted.Values[name])
		if !ok || !ownrules.IsOwnName(name) {
			wrong = append(wrong, "/values/"+strings.NewReplacer("~", "~0", "/", "~1").Replace(name))
		}
		values[name] = value
	}
	if len(values) > lists.MaxTimerValues || lists.TextsIn(values) > lists.MaxTimerTexts {
		wrong = append(wrong, "/values")
	}
	if wrong != nil {
		return nil, wrong
	}
	timer, ok := lists.NewTimer(wanted.At, lists.ByYou, values, now)
	if !ok { // it checks no more than this, but a timer must never be left out without a word
		return nil, []string{""}
	}
	return timer, nil
}

// valueIn reads one of the values, and says whether a timer can have it.
func valueIn(written json.RawMessage) (any, bool) {
	var value any
	if json.Unmarshal(written, &value) != nil {
		return nil, false
	}
	if object, ok := value.(map[string]any); ok {
		id, _ := object["id"].(string)
		return rules.ID(id), len(object) == 1 && lists.CanKeep(rules.ID(id)) && (labels.IsPlace(id) || labels.IsByHand(id) || ownlabels.IsID(id))
	}
	return value, lists.CanKeep(value)
}
