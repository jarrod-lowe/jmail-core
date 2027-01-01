package lists

import (
	"reflect"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func thread(unread bool, labels ...string) rows.Item {
	on := rows.Item{}
	for _, label := range labels {
		on[label] = Entry("core", 1)
	}
	return rows.Item{
		Labels: &types.AttributeValueMemberM{Value: on}, "unread": &types.AttributeValueMemberBOOL{Value: unread},
	}
}

func TestOf(t *testing.T) {
	for name, tc := range map[string]struct {
		thread rows.Item
		want   []string
	}{
		"no thread":              {nil, nil},
		"before threads had any": {rows.Item{"unread": &types.AttributeValueMemberBOOL{Value: true}}, nil},
		"unread":                 {thread(true, "inbox"), []string{"all", "inbox", "unread"}},
		"read":                   {thread(false, "inbox"), []string{"all", "inbox"}},
		"another label":          {thread(false, "archive", "l1"), []string{"all", "archive", "l1"}},
		"trash":                  {thread(true, "trash", "l1"), []string{"trash"}},
		"spam":                   {thread(true, "spam"), []string{"spam"}},
	} {
		if got := of(tc.thread); !slices.Equal(got, tc.want) {
			t.Errorf("%s: the lists are %q, not %q", name, got, tc.want)
		}
	}
}

func TestPutOnAndTakeOff(t *testing.T) {
	before := thread(true, "trash")
	with := PutOn(before, "lb_1", "you", 5)
	entry, _ := on(with)["lb_1"].(*types.AttributeValueMemberM)
	if !Has(with, "lb_1") || Has(before, "lb_1") || !reflect.DeepEqual(entry.Value, rows.Item{"by": rows.Text("you"), "at": rows.Number(5)}) {
		t.Errorf("the entry is %+v, or the row from before changed", entry)
	}
	if with = PutOn(with, "flagged", "you", 5); Own(with) != 1 || Place(with) != "trash" {
		t.Errorf("%d of the labels are the account's own, or the place changed", Own(with))
	}
	// It keeps them in the trash, and they are lists again when it leaves.
	if out := Move(with, "inbox", "you", 6); !slices.Equal(of(out), []string{"all", "flagged", "inbox", "lb_1", "unread"}) {
		t.Errorf("out of the trash the lists are %q", of(out))
	}
	if without := TakeOff(with, "lb_1", "r"); Has(without, "lb_1") || !Has(without, "flagged") || !Has(with, "lb_1") {
		t.Error("it isn't off, or something else changed")
	}
}

// Only what a person does by hand is remembered, until they put the label on again.
func TestTakenOffByHand(t *testing.T) {
	both := PutOn(PutOn(thread(true, "inbox"), "a", "r", 1), "b", "you", 1)
	if IsByHand(both, "a") || !IsByHand(both, "b") || IsByHand(both, "c") {
		t.Error("who put them on is wrong")
	}
	if off := TakeOff(both, "a", "r"); off[takenOff] != nil {
		t.Error("what a rule took off is remembered")
	}
	one := TakeOff(both, "a", "you")
	two := TakeOff(one, "b", "you")
	if IsTakenOff(both, "a") || !IsTakenOff(one, "a") || IsTakenOff(one, "b") || !IsTakenOff(two, "a") || !IsTakenOff(two, "b") {
		t.Error("what was taken off is wrong")
	}
	if again := TakeOff(PutOn(one, "a", "r", 2), "a", "you"); len(offIn(again)) != 1 {
		t.Error("it is there twice")
	}
	if on := PutOn(two, "a", "r", 2); !IsTakenOff(on, "a") {
		t.Error("a rule made it forget")
	}
	back := PutOn(two, "a", "you", 2)
	if IsTakenOff(back, "a") || !IsTakenOff(back, "b") || !IsTakenOff(two, "a") {
		t.Error("putting one on is wrong, or changed the row from before")
	}
	if none := PutOn(back, "b", "you", 2); none[takenOff] != nil {
		t.Error("an empty list is left")
	}
}

func TestMove(t *testing.T) {
	before := thread(true, "inbox", "l1")
	want := thread(true, "inbox", "l1")
	after := Move(before, "archive", "you", 5)
	if Place(after) != "archive" || !slices.Equal(of(after), []string{"all", "archive", "l1", "unread"}) {
		t.Errorf("the lists are %q", of(after))
	}
	archive, _ := on(after)["archive"].(*types.AttributeValueMemberM)
	if entry := (rows.Item{"by": rows.Text("you"), "at": rows.Number(5), "from": rows.Text("inbox")}); !reflect.DeepEqual(archive.Value, entry) {
		t.Errorf("its place says %v", archive.Value)
	}
	if !reflect.DeepEqual(before, want) {
		t.Error("the row from before changed too")
	}
	if first := Move(rows.Item{}, "inbox", "core", 5); Place(first) != "inbox" || on(first)["inbox"].(*types.AttributeValueMemberM).Value["from"] != nil {
		t.Error("a thread with no labels isn't in its first place")
	}
}

// A move to another place clears the timer, and nothing else does. No change here is to the row from before.
func TestTimer(t *testing.T) {
	before := thread(true, "inbox")
	if TimerOf(before) != nil || TimerOf(nil) != nil {
		t.Error("a thread with no timer has one")
	}
	timed := WithTimer(before, "2027-01-08")
	if got := TimerOf(timed); got == nil || *got != (Timer{Day: "2027-01-08", Next: "now"}) || TimerOf(before) != nil {
		t.Errorf("the timer is %+v, or the row from before changed", got)
	}
	if TimerOf(PutOn(timed, "l1", "you", 5)) == nil {
		t.Error("a label cleared the timer")
	}
	if TimerOf(Move(timed, "archive", "you", 5)) != nil || TimerOf(WithTimer(timed, "")) != nil || TimerOf(timed) == nil {
		t.Error("the timer is still there, or the row from before changed")
	}
}

// Core treats a place that is only in the data like any other.
func TestAnotherPlace(t *testing.T) {
	was := labels.BuiltIn
	t.Cleanup(func() { labels.BuiltIn = was })
	labels.BuiltIn = append(slices.Clone(was), labels.Label{ID: "shops", Set: "place"})
	moved := Move(thread(false, "inbox"), "shops", "you", 5)
	if Place(moved) != "shops" || !slices.Equal(of(moved), []string{"all", "shops"}) {
		t.Errorf("the lists are %q", of(moved))
	}
	if back := Move(moved, "inbox", "you", 6); !slices.Equal(of(back), []string{"all", "inbox"}) {
		t.Errorf("then the lists are %q", of(back))
	}
}

// Clients work this out too, so it can't change. It is the example in DATA-MODEL.md, which sha256sum gives as well.
func TestFingerprint(t *testing.T) {
	if got := uint64(Fingerprint("t1", "r1")); got != 0x7b6036dd0a6e6eaf {
		t.Errorf("the fingerprint is %#x", got)
	}
}

func TestArrived(t *testing.T) {
	if n := Arrived(rows.Item{"count": rows.Number(3), "arrived": rows.Number(0)}); n != 0 {
		t.Errorf("the thread's number is %d", n)
	}
	if n := Arrived(rows.Item{"count": rows.Number(3)}); n != 3 {
		t.Errorf("without one it is %d", n)
	}
	if n := Arrived(nil); n != 0 {
		t.Errorf("that of no thread is %d", n)
	}
}
