package intake

import "testing"

// Clients hear of the thread of each message that is stored, and of nothing that changed nothing.
func TestTheListenersHearOfMail(t *testing.T) {
	w := newWorld(t)
	first := said(t, 1, "a")
	w.upload(first)
	thread := w.commit(first).ThreadID
	w.heard.Expect(t, "a new thread, and the label that the account starts with", "a1/"+thread, "a1/")

	w.commit(first)
	w.heard.Expect(t, "the same delivery again")

	first.envelope.DeliveryID = "another"
	w.commit(first)
	w.heard.Expect(t, "another delivery", "a1/"+thread)

	second := said(t, 2, "b")
	w.upload(second)
	if got := w.commit(second).ThreadID; got != thread {
		t.Fatal("the second message isn't in the thread of the first")
	}
	w.heard.Expect(t, "a message that joins the thread", "a1/"+thread)
}
