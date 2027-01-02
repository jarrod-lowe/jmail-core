package modify

import (
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
)

// Clients hear of each thread that changed, once, and of no other.
func TestTheListenersHearWhichThreadsChanged(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		first := w.said("one", in, start).ThreadID
		second := w.said("two", in, start).ThreadID
		name := func(thread string) string { return w.account + "/" + thread }
		seen := []Change{
			{Thread: first, Seen: new(true), Arrived: 1}, {Thread: "missing", Seen: new(false)}, {Thread: second, Seen: new(true), Arrived: 1},
		}
		w.do("k1", seen...)
		w.heard.Expect(t, "two marked as seen", name(first), name(second))
		w.do("k1", seen...)
		w.heard.Expect(t, "a repeat")
		w.do("k2", seen...)
		w.heard.Expect(t, "two that are seen already")

		w.do("k3", Change{Thread: first, Place: "spam", Arrived: 1}, Change{Thread: second, Seen: new(false)})
		w.heard.Expect(t, "one moved and one marked as unseen", name(first), name(second))
		w.do("k4", Change{Thread: first, Place: "inbox", Arrived: 1}) // which points its keys at it first
		w.heard.Expect(t, "one moved out of spam", name(first))
		if !w.do("k5", Change{Thread: first, Place: "trash", Arrived: 0})[0].Conflict {
			t.Fatal("the move wasn't refused")
		}
		w.heard.Expect(t, "a move that was refused")
	})
}
