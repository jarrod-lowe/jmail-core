package modify

import (
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
)

// Clients hear of each thread that changed, once, and of no other.
func TestTheListenersHearWhichThreadsChanged(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		first := w.said("one", in, start).ThreadID
		second := w.said("two", in, start).ThreadID
		name := func(thread string) string { return w.account + "/" + thread }
		read := []Change{
			{Thread: first, Read: true, Seen: start}, {Thread: "missing"}, {Thread: second, Read: true, Seen: start},
		}
		w.do("k1", read...)
		w.heard.Expect(t, "two marked as read", name(first), name(second))
		w.do("k1", read...)
		w.heard.Expect(t, "a repeat")
		w.do("k2", read...)
		w.heard.Expect(t, "two that are read already")

		w.do("k3", Change{Thread: first, Place: "spam", Seen: start}, Change{Thread: second, Read: false})
		w.heard.Expect(t, "one moved and one marked as unread", name(first), name(second))
		w.do("k4", Change{Thread: first, Place: "inbox", Seen: start}) // which points its keys at it first
		w.heard.Expect(t, "one moved out of spam", name(first))
		if !w.do("k5", Change{Thread: first, Place: "archive", Seen: start.Add(-time.Second)})[0].Conflict {
			t.Fatal("the move wasn't refused")
		}
		w.heard.Expect(t, "a move that was refused")
	})
}
