package lists

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

var (
	now  = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	when = time.Date(2027, 1, 7, 18, 0, 0, 0, time.UTC)
)

// A move to another place clears the timer, and nothing else does. No change here is to the row from before.
func TestTimer(t *testing.T) {
	before := thread(true, "inbox")
	if TimerOf(before) != nil || TimerOf(nil) != nil {
		t.Error("a thread with no timer has one")
	}
	values := map[string]any{"next": rules.ID("now"), "what": "now", "empty": "", "times": 2.5, "late": false}
	set, ok := NewTimer(when.Add(999*time.Microsecond), "r1", values, now)
	if !ok {
		t.Fatal("it can't be set")
	}
	timed := WithTimer(before, set)
	got := TimerOf(timed)
	if want := (&Timer{At: when, By: "r1", Values: values}); !reflect.DeepEqual(got, want) || !got.Is(set) || TimerOf(before) != nil {
		t.Errorf("the timer is %+v, or the row from before changed", got)
	}
	if got := TimerOf(WithTimer(before, &Timer{At: when, By: ByYou})); !got.Is(&Timer{At: when, By: ByYou}) {
		t.Errorf("with no values it is %+v", got)
	}
	if TimerOf(PutOn(timed, "l1", "you", 5)) == nil {
		t.Error("a label cleared the timer")
	}
	if TimerOf(Move(timed, "archive", "you", 5)) != nil || TimerOf(WithTimer(timed, nil)) != nil || TimerOf(timed) == nil {
		t.Error("the timer is still there, or the row from before changed")
	}
}

func TestTimersThatDiffer(t *testing.T) {
	is := Timer{At: when, By: ByYou, Values: map[string]any{"what": "a"}}
	for name, other := range map[string]*Timer{
		"none": nil, "another time": {At: when.Add(time.Millisecond), By: ByYou, Values: is.Values},
		"by another": {At: when, By: "r1", Values: is.Values}, "no values": {At: when, By: ByYou},
		"an ID": {At: when, By: ByYou, Values: map[string]any{"what": rules.ID("a")}},
	} {
		if is.Is(other) || other.Is(&is) {
			t.Errorf("%s: it is the same", name)
		}
	}
	if none := (*Timer)(nil); !none.Is(nil) {
		t.Error("no timer isn't the same as none")
	}
}

func TestWhenATimerCanBe(t *testing.T) {
	for at, want := range map[string]bool{
		"2027-01-01T00:00:00Z": true, "2020-02-29T05:00:00Z": true, "1970-01-01T00:00:00Z": true, "1969-12-31T23:59:59Z": false,
		"2028-02-05T00:00:00Z": true, "2028-02-05T00:00:01Z": false, "9999-01-01T00:00:00Z": false,
	} {
		moment, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := NewTimer(moment, ByYou, nil, now); ok != want || CanBeAt(moment, now) != want {
			t.Errorf("%s: whether it can be isn't %t", at, want)
		}
	}
}

func TestWhatATimerCanKeep(t *testing.T) {
	for name, c := range map[string]struct {
		value any
		want  bool
	}{
		"a long text":   {strings.Repeat("ā", MaxTimerText), true},
		"too long":      {strings.Repeat("a", MaxTimerText+1), false},
		"a large one":   {-1e125, true},
		"too large":     {1e126, false},
		"endless":       {math.Inf(1), false},
		"no number":     {math.NaN(), false},
		"too small":     {1e-131, false},
		"nothing":       {nil, false},
		"a moment":      {when, false},
		"a list":        {[]any{"a"}, false},
		"zero":          {0.0, true},
		"an ID":         {rules.ID("inbox"), true},
		"a long ID":     {rules.ID(strings.Repeat("a", MaxTimerText+1)), false},
		"true or false": {true, true},
	} {
		if _, ok := NewTimer(when, ByYou, map[string]any{"it": c.value}, now); ok != c.want || CanKeep(c.value) != c.want {
			t.Errorf("%s: whether it can be kept isn't %t", name, c.want)
		}
	}
	many := map[string]any{}
	for n := range MaxTimerValues + 1 {
		many[strings.Repeat("a", n+1)] = true
	}
	if _, ok := NewTimer(when, ByYou, many, now); ok {
		t.Error("it can have too many values")
	}
	long := map[string]any{}
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		long[name] = strings.Repeat("ā", MaxTimerText)
	}
	if _, ok := NewTimer(when, ByYou, long, now); !ok {
		t.Error("it can't have the most text")
	}
	long["f"] = "a"
	if _, ok := NewTimer(when, ByYou, long, now); ok {
		t.Error("it can have too much text")
	}
}

// Those that step 6.12 made only say a day. They are in the test environment, and are as none.
func TestTimersFromBefore(t *testing.T) {
	old := thread(true, "day")
	old[timer] = &types.AttributeValueMemberM{Value: rows.Item{"date": rows.Text("2027-01-08"), "next": rows.Text("now")}}
	if got := TimerOf(old); got != nil || dueOf("a1", "t1", old) != nil {
		t.Errorf("it has %+v", got)
	}
	if old = Move(old, "inbox", ByYou, 5); old[timer] != nil {
		t.Error("a move leaves it")
	}
}
