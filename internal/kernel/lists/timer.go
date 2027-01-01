package lists

import (
	"maps"
	"math"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// The limits on a timer.
const (
	MaxTimerValues = 10
	MaxTimerText   = 500 // characters in a text among its values
	MaxTimerID     = 32  // in an ID. Those of places and labels are shorter
	// MaxTimerTexts is how many characters all of its texts can have together. Otherwise a page of the longest threads could be
	// more than Lambda can send.
	MaxTimerTexts = 2500
	MaxDaysAhead  = 400
)

// timer is the name, in a thread's row, of its timer. It is a map, with the time in milliseconds, who set it, and its values.
const timer = "timer"

// Timer is when the rules for the event time.comes run on a thread, and what whoever set it left for them to read. None of
// those values means anything to core.
type Timer struct {
	At     time.Time // to the millisecond, in UTC
	By     string    // ByYou, or the ID of a rule
	Values map[string]any
}

// NewTimer is a timer as a thread's row gives it back. It isn't ok if CanBeAt or CanKeep say no to any of it, or if it has
// too many values, or too much text in them.
func NewTimer(at time.Time, by string, values map[string]any, now time.Time) (*Timer, bool) {
	if !CanBeAt(at, now) || len(values) > MaxTimerValues || TextsIn(values) > MaxTimerTexts {
		return nil, false
	}
	for _, value := range values {
		if !CanKeep(value) {
			return nil, false
		}
	}
	return &Timer{At: time.UnixMilli(at.UnixMilli()).UTC(), By: by, Values: values}, true
}

// CanBeAt says whether a timer can be for this time, if it is set now. One that has passed can, and then it comes as soon as
// anything looks: an undo may put back a timer that is late. No key can have a time before 1970.
func CanBeAt(at, now time.Time) bool {
	return at.UnixMilli() >= 0 && !at.After(now.Add(MaxDaysAhead*24*time.Hour))
}

// CanKeep says whether a timer can have this among its values: a text that isn't too long, a number that DynamoDB can hold,
// true or false, or an ID.
func CanKeep(value any) bool {
	switch v := value.(type) {
	case string:
		return utf8.RuneCountInString(v) <= MaxTimerText
	case rules.ID:
		return len(v) <= MaxTimerID
	case float64: // from 1e-130 to just under 1e126
		return v == 0 || math.Abs(v) >= 1e-130 && math.Abs(v) <= 1e125
	case bool:
		return true
	}
	return false
}

// TextsIn is how many characters the texts among these values have together.
func TextsIn(values map[string]any) (count int) {
	for _, value := range values {
		if text, ok := value.(string); ok {
			count += utf8.RuneCountInString(text)
		}
	}
	return count
}

// Is says whether two timers are the same: for the same time, with the same values, and set by the same.
func (t *Timer) Is(other *Timer) bool {
	if t == nil || other == nil {
		return t == other
	}
	return t.At.Equal(other.At) && t.By == other.By && maps.Equal(t.Values, other.Values)
}

// TimerOf is the thread's timer, or nil if it has none. One from before step 6.20 is none, as it only says a day.
func TimerOf(thread rows.Item) *Timer {
	is, _ := thread[timer].(*types.AttributeValueMemberM)
	if is == nil {
		return nil
	}
	at, ok := is.Value["at"].(*types.AttributeValueMemberN)
	if !ok {
		return nil
	}
	ms, err := strconv.ParseInt(at.Value, 10, 64)
	if err != nil {
		return nil
	}
	found := &Timer{At: time.UnixMilli(ms).UTC(), By: text(is.Value["by"]), Values: map[string]any{}}
	values, _ := is.Value["values"].(*types.AttributeValueMemberM)
	if values == nil {
		return found
	}
	for name, value := range values.Value {
		switch v := value.(type) {
		case *types.AttributeValueMemberS:
			found.Values[name] = v.Value
		case *types.AttributeValueMemberBOOL:
			found.Values[name] = v.Value
		case *types.AttributeValueMemberN:
			if n, err := strconv.ParseFloat(v.Value, 64); err == nil {
				found.Values[name] = n
			}
		case *types.AttributeValueMemberM: // so that no text is ever taken for an ID
			found.Values[name] = rules.ID(text(v.Value["id"]))
		}
	}
	return found
}

// WithTimer gives a thread's row with this timer in place of any that it has, or with none for nil. It leaves the row that it
// gets as it was.
func WithTimer(thread rows.Item, t *Timer) rows.Item {
	thread = maps.Clone(thread)
	delete(thread, timer)
	if t == nil {
		return thread
	}
	values := rows.Item{}
	for name, value := range t.Values {
		switch v := value.(type) {
		case string:
			values[name] = rows.Text(v)
		case bool:
			values[name] = &types.AttributeValueMemberBOOL{Value: v}
		case float64:
			values[name] = &types.AttributeValueMemberN{Value: strconv.FormatFloat(v, 'g', -1, 64)}
		case rules.ID:
			values[name] = &types.AttributeValueMemberM{Value: rows.Item{"id": rows.Text(string(v))}}
		}
	}
	thread[timer] = &types.AttributeValueMemberM{Value: rows.Item{
		"at": rows.Number(t.At.UnixMilli()), "by": rows.Text(t.By), "values": &types.AttributeValueMemberM{Value: values},
	}}
	return thread
}

// dueOf is the key of the row for the thread's timer, or nil if it has none.
func dueOf(account, thread string, row rows.Item) rows.Item {
	if t := TimerOf(row); t != nil {
		return rows.DueKey(account, t.At, thread)
	}
	return nil
}
