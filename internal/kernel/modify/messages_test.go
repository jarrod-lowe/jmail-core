package modify

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/unseen"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func (w *world) marks(key, thread string, seen bool, messages ...string) lists.Thread {
	w.Helper()
	got, err := w.modifier().MarkMessages(w.Context(), key, thread, messages, seen)
	if err != nil {
		w.Fatal(err)
	}
	if text(w.row(rows.ThreadKey(w.account, thread))[rows.Rev]) != got.Rev {
		w.Error("the reply isn't the thread as it is now")
	}
	return got
}

// unseenAre fails unless these messages of the thread are unseen, and no others, as whoever reads the thread has it.
func (w *world) unseenAre(what, thread string, want ...string) {
	w.Helper()
	read, err := threads.Read(w.Context(), w.client, threadstest.Table, w.account, thread, "")
	if err != nil {
		w.Fatal(err)
	}
	var got []string
	for _, m := range read.Messages {
		if !m.Seen {
			got = append(got, m.ID)
		}
	}
	slices.Sort(got)
	if want = slices.Sorted(slices.Values(want)); !slices.Equal(got, want) {
		w.Errorf("%s: %d messages are unseen, not %d, or they are others", what, len(got), len(want))
	}
	if read.Seen == (len(want) > 0) {
		w.Errorf("%s: whether the thread is unseen is %t", what, !read.Seen)
	}
}

func idsOf(messages []intake.Committed) (ids []string) {
	for _, m := range messages {
		ids = append(ids, m.MessageID)
	}
	return ids
}

// The done-when of the step: marking one message leaves the others alone.
func TestMarkingSomeMessages(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		var ids []string
		for n := range 4 {
			ids = append(ids, w.said("c", in, start.Add(time.Duration(n)*time.Minute)).MessageID)
		}
		id := text(w.row(rows.MessageKey(w.account, ids[0]))["thread"])
		w.answered("c", id, start.Add(time.Hour))
		w.unseenAre("at first", id, ids...)

		if got := w.marks("k1", id, true, ids[1], ids[3]); got.Seen {
			t.Error("the thread is seen, though two messages aren't")
		}
		w.unseenAre("two seen", id, ids[0], ids[2])
		w.check(1, id)
		if got := w.marks("k2", id, true, ids[2], ids[0]); !got.Seen {
			t.Error("the thread is unseen, though no message is")
		}
		w.unseenAre("all seen", id)
		w.check(0, id)
		if got := w.marks("k3", id, false, ids[1]); got.Seen {
			t.Error("the thread is seen, though a message isn't")
		}
		w.unseenAre("an older one unseen", id, ids[1])
		w.check(1, id)
		// Marking the thread marks only its last message unseen, though the thread is unseen.
		w.one("k4", Change{Thread: id, Seen: new(false)})
		w.unseenAre("the last one unseen too", id, ids[1], ids[3])
		w.one("k5", Change{Thread: id, Seen: new(true), Arrived: 4})
		w.unseenAre("the thread seen", id)
		w.check(0, id)

		log := w.changesOf()
		slices.SortFunc(log, func(a, b rows.Item) int { return strings.Compare(text(a[rows.SK]), text(b[rows.SK])) })
		for i, want := range [][]string{{ids[1], ids[3]}, {ids[2], ids[0]}, {ids[1]}} {
			if got := textsIn(log[i]["messages"]); !slices.Equal(got, want) || !slices.Equal(textsIn(log[i]["threads"]), []string{id}) {
				t.Errorf("change %d: the log names %d messages, or others, or another thread", i, len(got))
			}
		}
	})
}

// A mark that changes nothing leaves the thread's row, and is remembered.
func TestMarkingWhatIsSoAlready(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		stored := w.said("c", in, start)
		id := stored.ThreadID
		before := w.row(rows.ThreadKey(w.account, id))
		if got := w.marks("k1", id, false, stored.MessageID); got.Rev != text(before[rows.Rev]) || got.Seen {
			t.Error("the thread changed")
		}
		w.heard.Expect(t, "nothing changed")
		if log := w.changesOf(); len(log) != 1 || textsIn(log[0]["messages"]) != nil || textsIn(log[0]["threads"]) != nil {
			t.Error("the log says that something changed")
		}
		w.marks("k2", id, true, stored.MessageID)
		w.heard.Expect(t, "marked seen", w.account+"/"+id)
		if got := w.marks("k1", id, false, stored.MessageID); !got.Seen {
			t.Error("the repeat undid another change")
		}
		w.heard.Expect(t, "a repeat")
		w.check(0, id)
	})
}

func TestMarkingWithAKeyOfAnotherRequest(t *testing.T) {
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	one, two := w.said("c", in, start), w.said("c", in, start.Add(time.Minute))
	id := one.ThreadID
	w.marks("k1", id, true, one.MessageID)
	for name, again := range map[string]func() error{
		"unseen": func() error {
			_, err := w.modifier().MarkMessages(t.Context(), "k1", id, []string{one.MessageID}, false)
			return err
		},
		"another message": func() error {
			_, err := w.modifier().MarkMessages(t.Context(), "k1", id, []string{two.MessageID}, true)
			return err
		},
		"another call": func() error {
			_, err := w.modifier().Do(t.Context(), "k1", []Change{{Thread: id, Seen: new(true), Arrived: 1}})
			return err
		},
	} {
		if err := again(); !errors.Is(err, repeats.ErrKeyUsed) {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
	w.unseenAre("after those", id, two.MessageID)
}

// If one of the messages can't be marked, none is.
func TestMarkingWhatCanNotBeMarked(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		stored, other := w.said("c", in, start), w.said("d", in, start)
		id := stored.ThreadID
		w.answered("c", id, start.Add(time.Minute))
		own := w.membersOf(id)[1]
		for name, c := range map[string]struct {
			thread   string
			messages []string
		}{
			"no such thread":              {"nosuchthread", []string{stored.MessageID}},
			"no such message":             {id, []string{stored.MessageID, "nosuchmessage"}},
			"a message of another thread": {id, []string{stored.MessageID, other.MessageID}},
			"that, and one of its own":    {id, []string{own, other.MessageID}},
		} {
			_, err := w.modifier().MarkMessages(t.Context(), "k1", c.thread, c.messages, true)
			if !errors.Is(err, ErrNotFound) || strings.Contains(err.Error(), id) || strings.Contains(err.Error(), other.MessageID) {
				t.Errorf("%s: the error is %v", name, err)
			}
		}
		for _, seen := range []bool{true, false} {
			_, err := w.modifier().MarkMessages(t.Context(), "k1", id, []string{stored.MessageID, own}, seen)
			if of, ok := errors.AsType[*OwnError](err); !ok || !slices.Equal(of.Messages, []int{1}) {
				t.Errorf("one of its own: the error is %v", err)
			}
		}
		if n := len(w.changesOf()); n != 0 {
			t.Errorf("there are %d changes", n)
		}
		w.unseenAre("after those", id, stored.MessageID)
		w.check(2, id, other.ThreadID)
	})
}

func TestMarkingThatLosesEveryTime(t *testing.T) {
	table, lose := dynamotest.NewTable(t, dynamotest.Faults{}), false
	w := newWorld(t, "a1", dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if lose && r.Operation == "TransactWriteItems" {
			return dynamotest.Cancelled("TransactionConflict")
		}
		return table.Answer(r)
	}))
	stored := w.said("c", in, start)
	lose = true
	if _, err := w.modifier().MarkMessages(t.Context(), "k1", stored.ThreadID, []string{stored.MessageID}, true); !errors.Is(err, commit.ErrConflict) {
		t.Errorf("the error is %v", err)
	}
	w.check(1, stored.ThreadID)
}

// However many messages there are, the thread's row is all that changes, and it stays small.
func TestMarkingAHundredMessages(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := newWorld(t, "a1", table)
	var ids []string
	for n := range 100 {
		ids = append(ids, w.said("c", in, start.Add(time.Duration(n)*time.Second)).MessageID)
	}
	id := text(w.row(rows.MessageKey("a1", ids[0]))["thread"])
	if n := len(unseen.Of(w.row(rows.ThreadKey("a1", id)))); n != 1 {
		t.Errorf("the numbers are in %d ranges, not 1", n)
	}
	for i, seen := range []bool{true, false} {
		had := len(table.Requests())
		if got := w.marks("k"+strconv.Itoa(i), id, seen, ids...); got.Seen != seen {
			t.Errorf("it was to be seen: %t. It is unseen: %t", seen, !got.Seen)
		}
		// The key, the log, the thread, and a row and a month in each of three lists.
		if got := transactions(table.Requests()[had:]); !slices.Equal(got, []int{9}) {
			t.Errorf("the transactions have %v rows, not 9 in one", got)
		}
	}
	w.check(1, id)
}

// The messages of a thread from before step 5.4 have no numbers. Those that are marked unseen get one, each its own.
func TestMarkingOldMessages(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		old := w.old("c", 5, true)
		id, ids := old[0].ThreadID, idsOf(old)
		w.unseenAre("at first", id)
		// One after another, and not in their order, so that a position among those with no number would come twice.
		w.marks("k1", id, false, ids[2])
		w.unseenAre("one", id, ids[2])
		w.marks("k2", id, false, ids[3], ids[0])
		w.unseenAre("three", id, ids[0], ids[2], ids[3])
		w.marks("k3", id, true, ids[2])
		w.marks("k4", id, true, ids[1]) // which is seen, and has no number
		w.unseenAre("two", id, ids[0], ids[3])
		w.check(1, id)
		w.one("k5", Change{Thread: id, Seen: new(false)})
		w.unseenAre("the last one too", id, ids[0], ids[3], ids[4])
		next := w.arrives("c", start.Add(-time.Hour), false).MessageID
		w.unseenAre("a new one too", id, ids[0], ids[3], ids[4], next)
		w.marks("k6", id, false, ids...)
		w.unseenAre("all of them", id, append(slices.Clone(ids), next)...)
		numbers := map[int64]bool{}
		for _, m := range ids {
			numbers[number(w.row(rows.MessageKey(w.account, m))[arrived])] = true
		}
		for n := range int64(5) {
			if !numbers[n+1] {
				t.Errorf("no message has the number %d", n+1)
			}
		}
		w.check(1, id)
		w.one("k7", Change{Thread: id, Seen: new(true), Arrived: 5})
		w.unseenAre("those that the person knew of are seen", id, next)
		w.check(1, id)
	})
}

// A thread that was unseen before step 5.6 stays so because of its last message, whatever happens to it next.
func TestAnUnseenThreadFromBeforeThis(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		for name, c := range map[string]struct {
			change func(id string, old []string) string // it gives a message that came in
			unseen []int                                // which of the old ones are, after it
		}{
			"nothing": {func(string, []string) string { return "" }, []int{2}},
			"a new message": {func(id string, _ []string) string {
				return w.arrives(id, start.Add(time.Hour), false).MessageID
			}, []int{2}},
			"an older one unseen": {func(id string, old []string) string {
				w.marks("k"+id, id, false, old[0])
				return ""
			}, []int{0, 2}},
			"the last one seen": {func(id string, old []string) string {
				w.marks("k"+id, id, true, old[2])
				return ""
			}, nil},
			"the last one unseen, as it is": {func(id string, old []string) string {
				w.marks("k"+id, id, false, old[2])
				return ""
			}, []int{2}},
			"the thread moved": {func(id string, _ []string) string {
				w.one("k"+id, Change{Thread: id, Place: "now", Arrived: 3})
				return ""
			}, []int{2}},
			"a new message, and the last old one seen": {func(id string, old []string) string {
				next := w.arrives(id, start.Add(time.Hour), false).MessageID
				w.marks("k"+id, id, true, old[2])
				return next
			}, nil},
		} {
			for _, numbered := range []bool{false, true} {
				conversation := fmt.Sprint(name, numbered)
				messages := w.old(conversation, 3, false)
				id, old := messages[0].ThreadID, idsOf(messages)
				if numbered { // it is from between those steps
					row := w.row(rows.ThreadKey(w.account, id))
					row[arrived] = rows.Number(3)
					w.put(row)
					for i, m := range old {
						w.Change(m, func(row rows.Item) { row[arrived] = rows.Number(int64(i + 1)) })
						member := rowWithRev(rows.MessageInThread(w.account, id, m, start.Add(time.Duration(i)*time.Minute)))
						member[arrived] = rows.Number(int64(i + 1))
						w.put(member)
					}
				}
				// The key of the conversation leads to the thread, so a message that joins its ID has to as well.
				w.put(rowWithRev(w.keyTo(id, conversation)))
				want := []string{}
				if next := c.change(id, old); next != "" {
					want = append(want, next)
				}
				for _, i := range c.unseen {
					want = append(want, old[i])
				}
				w.unseenAre(conversation, id, want...)
			}
		}
	})
}

// keyTo is a key that is the ID of a thread, as that of the conversation is.
func (w *world) keyTo(thread, conversation string) rows.Item {
	w.Helper()
	row := w.keyOfMessage(conversation)
	row[rows.PK] = rows.StrongKey(w.account, "madeup", thread)[rows.PK]
	return row
}

// Before step 5.4 all messages of a thread counted, so their numbers can't be those of the ones that came later. More of them
// than fit in a change are refused, with nothing changed.
func TestTooManyOldMessages(t *testing.T) {
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	messages := w.old("c", 60, true)
	id := messages[0].ThreadID
	if _, err := w.modifier().MarkMessages(t.Context(), "k1", id, idsOf(messages), false); err == nil {
		t.Error("60 are marked")
	}
	w.unseenAre("after that", id)
	w.marks("k1", id, false, idsOf(messages)[:35]...)
	w.check(1, id)
}

// Several people mark messages while others arrive. In the end the thread, its messages and its lists agree, and no message
// that nobody marked is seen.
func TestMarkingMessagesAtOnce(t *testing.T) {
	everywhere(t, dynamotest.Faults{Conflict: 0.05}, func(t *testing.T, w *world) {
		messages := w.old("c", 6, false)
		id, ids := messages[0].ThreadID, idsOf(messages)
		done := make(chan struct{})
		var group sync.WaitGroup
		for person := range 3 {
			group.Go(func() {
				for n := 0; ; n++ {
					select {
					case <-done:
						return
					default:
					}
					some := []string{ids[rand.IntN(3)], ids[3+rand.IntN(3)]}
					key := fmt.Sprintf("p%d-%d", person, n)
					var err error
					if n%4 == 0 {
						_, err = w.modifier().Do(t.Context(), key, []Change{{Thread: id, Seen: new(true), Arrived: 6}})
					} else {
						_, err = w.modifier().MarkMessages(t.Context(), key, id, some, rand.IntN(2) == 0)
					}
					if err != nil && !errors.Is(err, commit.ErrConflict) {
						t.Error(err)
						return
					}
				}
			})
		}
		var later []string
		for n := range 10 {
			later = append(later, w.arrives("c", start.Add(time.Duration(n)*time.Hour), false).MessageID)
		}
		close(done)
		group.Wait()
		had := map[int64]bool{}
		for _, m := range slices.Concat(ids, later) {
			n := number(w.row(rows.MessageKey(w.account, m))[arrived])
			if n > 0 && had[n] {
				t.Errorf("two messages have the number %d", n)
			}
			had[n] = true
		}
		for _, m := range later {
			if w.isSeen(m) {
				t.Error("a message is seen that nobody marked")
			}
		}
		w.check(1, id)
	})
}
