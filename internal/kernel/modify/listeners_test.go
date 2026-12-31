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
		read := []Change{
			{Thread: first, Read: new(true), Arrived: 1}, {Thread: "missing", Read: new(false)}, {Thread: second, Read: new(true), Arrived: 1},
		}
		w.do("k1", read...)
		w.heard.Expect(t, "two marked as read", name(first), name(second))
		w.do("k1", read...)
		w.heard.Expect(t, "a repeat")
		w.do("k2", read...)
		w.heard.Expect(t, "two that are read already")

		w.do("k3", Change{Thread: first, Place: "spam", Arrived: 1}, Change{Thread: second, Read: new(false)})
		w.heard.Expect(t, "one moved and one marked as unread", name(first), name(second))
		w.do("k4", Change{Thread: first, Place: "inbox", Arrived: 1}) // which points its keys at it first
		w.heard.Expect(t, "one moved out of spam", name(first))
		if !w.do("k5", Change{Thread: first, Place: "trash", Arrived: 0})[0].Conflict {
			t.Fatal("the move wasn't refused")
		}
		w.heard.Expect(t, "a move that was refused")
	})
}
