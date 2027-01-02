package modify

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/unread"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// places are those that a person can move a thread to.
func places() (ids []string) {
	for _, l := range labels.BuiltIn {
		if labels.IsPlaceByHand(l.ID) {
			ids = append(ids, l.ID)
		}
	}
	return ids
}

func (w *world) keyOfMessage(conversation string) rows.Item {
	w.Helper()
	return w.row(rows.StrongKey(w.account, "madeup", conversation))
}

// Half of the done-when of the step: each move can be reversed, with what the reply says of the thread.
func TestEveryMoveCanBeReversed(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		n := 0
		move := func(place string) lists.Thread {
			n++
			return w.one("k"+strconv.Itoa(n), Change{Thread: id, Place: place, Read: new(false), Arrived: 1}) // or to archive would mark it read
		}
		for _, from := range places() {
			for _, to := range places() {
				before := move(from)
				after := move(to)
				w.check(1, id)
				if after.Place != to {
					t.Fatalf("%s to %s: it is in %s", from, to, after.Place)
				}
				if from == to {
					if after.Rev != before.Rev {
						t.Errorf("%s: moving it to where it is changed it", from)
					}
					continue
				}
				if len(after.Labels) != 1 || after.Labels[0].ID != to || after.Labels[0].By != "you" || after.Labels[0].From != from ||
					time.Since(after.Labels[0].At).Abs() > time.Minute {
					t.Errorf("%s to %s: the labels are %+v", from, to, after.Labels)
				}
				back := move(after.Labels[0].From)
				if back.Place != from || back.Unread != before.Unread || back.LastAt != before.LastAt || back.Count != before.Count {
					t.Errorf("%s to %s and back: the thread is %+v, and was %+v", from, to, back, before)
				}
			}
		}
	})
}

func TestAMoveIsLogged(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		before := w.row(rows.ThreadKey(w.account, id))
		w.one("k1", Change{Thread: id, Place: "archive", Arrived: 1})
		if after := w.row(rows.ThreadKey(w.account, id)); text(after["contentRev"]) != text(before["contentRev"]) {
			t.Error("contentRev changed, so it would get a new summary")
		}
		log := w.changesOf()
		if len(log) != 1 {
			t.Fatalf("there are %d rows in the log, not 1", len(log))
		}
		threads, messages := log[0]["threads"].(*types.AttributeValueMemberL).Value, log[0]["messages"].(*types.AttributeValueMemberL).Value
		if len(threads) != 1 || text(threads[0]) != id || len(messages) != 0 {
			t.Error("the log doesn't say what changed")
		}
	})
}

// A thread with a message that the person doesn't know of doesn't go to trash or spam, and the others do. A repeat says so
// again.
func TestAMoveToTrashThatCrossesAMessage(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id, other := w.said("c", in, start).ThreadID, w.said("d", in, start).ThreadID
		w.said("c", in, start.Add(time.Millisecond))
		before := w.row(rows.ThreadKey(w.account, id))
		for i, place := range []string{"trash", "spam"} {
			changes := []Change{
				{Thread: id, Place: place, Arrived: 1}, {Thread: other, Place: place, Arrived: 1},
				{Thread: "nosuchthread", Place: place, Arrived: 1},
			}
			for _, what := range []string{"first", "repeat"} {
				got := w.do("k"+strconv.Itoa(i), changes...)
				if !got[0].Conflict || got[0].Thread == nil || got[0].Thread.Place != "inbox" || got[0].Thread.Rev != text(before[rows.Rev]) {
					t.Errorf("%s: the result for the one with a new message is %+v", what, got[0])
				}
				if got[1].Conflict || got[1].Thread == nil || got[1].Thread.Place != place {
					t.Errorf("%s: the result for the other is %+v", what, got[1])
				}
				if got[2] != (Result{}) {
					t.Errorf("%s: the result for no thread is %+v", what, got[2])
				}
			}
		}
		w.check(2, id, other)

		// A message of the account's own hides nothing.
		w.answered("c", id, start.Add(time.Hour))
		w.one("k3", Change{Thread: id, Place: "trash", Arrived: 2})
		w.check(2, id, other)
	})
}

// arrives stores a message that came in to the conversation, from an address that is sure.
func (w *world) arrives(conversation string, at time.Time, automatic bool) intake.Committed {
	w.Helper()
	return w.Store(contract.Content{Display: contract.Display{Text: "Hello"}, Text: contract.Text{Body: "Hello", Full: "Hello"}},
		func(e *contract.Envelope, _ *[]intake.File) {
			e.SortAt, e.SenderVerified, e.Variables = at, contract.VerifiedYes, map[string]any{contract.VariableAutomatic: automatic}
			e.Threading = contract.Threading{Own: e.DedupeKey, Joins: []string{conversation}}
			e.Participants = []contract.Participant{{Role: contract.RoleFrom, Address: contract.Address{Kind: "madeup", Value: "ana@madeup.example"}}}
		})
}

// Half of the done-when of step 5.4: the thread ends where it would be if what the person missed had come after the
// move.
func TestAMoveRunsTheRulesForWhatWasNotSeen(t *testing.T) {
	for name, c := range map[string]struct {
		place         string
		missed        []bool // whether each is automatic
		to, by, moved string
	}{
		"archive":               {"archive", []bool{false}, "inbox", "back-again", "archive"},
		"archive, automatic":    {"archive", []bool{true}, "inbox", "back-again", "archive"},
		"desk":                  {"desk", []bool{false}, "now", "answers", "desk"},
		"desk, automatic":       {"desk", []bool{true}, "desk", "you", "inbox"},
		"desk, automatic first": {"desk", []bool{true, false}, "now", "answers", "desk"},
		"desk, automatic last":  {"desk", []bool{false, true}, "now", "answers", "desk"},
		"now":                   {"now", []bool{false}, "now", "you", "inbox"},
	} {
		t.Run(name, func(t *testing.T) {
			everywhere(t, dynamotest.Faults{Conflict: 0.05}, func(t *testing.T, w *world) {
				id := w.arrives("c", start, false).ThreadID
				change := Change{Thread: id, Place: c.place, Arrived: 1}
				for i, automatic := range c.missed {
					w.arrives("c", start.Add(time.Duration(i+1)*time.Minute), automatic)
				}
				for _, what := range []string{"first", "repeat"} {
					got := w.one("k1", change)
					if got.Place != c.to || len(got.Labels) != 1 || got.Labels[0].By != c.by || got.Labels[0].From != c.moved || !got.Unread {
						t.Errorf("%s: the thread is in %s, unread %t, with %+v", what, got.Place, got.Unread, got.Labels)
					}
				}
				if n := len(w.changesOf()); n != 1 {
					t.Errorf("there are %d changes, not 1", n)
				}
				w.check(1, id)
			})
		})
	}
}

// The two gaps that the time of a message left: one of the same millisecond, and one that core got late.
func TestAMessageWithATimeThatWasSeen(t *testing.T) {
	for name, at := range map[string]time.Time{"the same": start, "earlier": start.Add(-time.Hour)} {
		t.Run(name, func(t *testing.T) {
			everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
				first := w.arrives("c", start, false)
				id := first.ThreadID
				shown := w.one("k0", Change{Thread: id, Read: new(false)})
				if shown.Arrived != 1 {
					t.Fatalf("the thread's number is %d", shown.Arrived)
				}
				w.one("k1", Change{Thread: id, Read: new(true), Arrived: shown.Arrived})
				w.check(0, id)
				missed := w.arrives("c", at, false)
				w.check(1, id)

				// Marking read again what the person knew of leaves the other unread.
				if got := w.one("k2", Change{Thread: id, Read: new(true), Arrived: shown.Arrived}); !got.Unread || got.Arrived != 2 || w.isRead(missed.MessageID) {
					t.Errorf("the thread is %+v", got)
				}
				if got := w.do("k3", Change{Thread: id, Place: "trash", Arrived: shown.Arrived})[0]; !got.Conflict {
					t.Error("it is in the trash")
				}
				if got := w.one("k4", Change{Thread: id, Place: "archive", Arrived: shown.Arrived}); got.Place != "inbox" {
					t.Errorf("it is in %s", got.Place)
				}
				if got := w.one("k5", Change{Thread: id, Read: new(true), Arrived: 2}); got.Unread || !w.isRead(missed.MessageID) {
					t.Error("it isn't read, though the person knew of it")
				}
				w.check(0, id)
			})
		})
	}
}

// Marking read marks all that the person knew of, whatever their times.
func TestAllThatWasSeen(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		first := w.arrives("c", start.Add(time.Hour), false)
		late := w.arrives("c", start, false)
		missed := w.arrives("c", start.Add(-time.Hour), false)
		w.one("k1", Change{Thread: late.ThreadID, Read: new(true), Arrived: 2})
		if !w.isRead(first.MessageID) || !w.isRead(late.MessageID) || w.isRead(missed.MessageID) || len(w.changesOf()) != 1 {
			t.Error("it isn't those that the person knew of that are read, and only those")
		}
		w.check(1, late.ThreadID)
	})
}

// Threads from before messages had numbers go on, with what they had before counted as known.
func TestAThreadFromBeforeNumbers(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		messages := w.old("c", 2, true)
		first, second, id := messages[0], messages[1], messages[0].ThreadID

		shown := w.one("k1", Change{Thread: id, Read: new(false)}) // as it is already
		if shown.Arrived != 2 {
			t.Fatalf("its number is %d, not how many messages it has", shown.Arrived)
		}
		third := w.arrives("c", start.Add(2*time.Minute), false)
		if got := w.one("k2", Change{Thread: id, Read: new(true), Arrived: shown.Arrived}); !got.Unread || got.Arrived != 3 {
			t.Errorf("the thread is %+v", got)
		}
		if !w.isRead(first.MessageID) || !w.isRead(second.MessageID) || w.isRead(third.MessageID) {
			t.Error("it isn't those that the person knew of that are read, and only those")
		}
		if got := w.one("k3", Change{Thread: id, Place: "archive", Arrived: shown.Arrived}); got.Place != "inbox" {
			t.Errorf("it is in %s", got.Place)
		}
		if got := w.one("k4", Change{Thread: id, Place: "archive", Arrived: 3}); got.Place != "archive" {
			t.Errorf("it is in %s, though the person knew of everything", got.Place)
		}
		w.check(0, id) // "Archived is read" is on
	})
}

// old stores this many messages that came in to a conversation, a minute after each other, as core had them before step 5.4:
// with no numbers. Its thread is unread, or read.
func (w *world) old(conversation string, count int, isUnread bool) (messages []intake.Committed) {
	w.Helper()
	for i := range count {
		at := start.Add(time.Duration(i) * time.Minute)
		m := w.arrives(conversation, at, false)
		w.Change(m.MessageID, func(row rows.Item) { delete(row, arrived) })
		w.put(rowWithRev(rows.MessageInThread(w.account, m.ThreadID, m.MessageID, at)))
		messages = append(messages, m)
	}
	if !isUnread {
		w.one("old "+conversation, Change{Thread: messages[0].ThreadID, Read: new(true), Arrived: int64(count)})
	}
	row := w.row(rows.ThreadKey(w.account, messages[0].ThreadID))
	unread.Numbers(nil).Save(row)
	row["unread"] = &types.AttributeValueMemberBOOL{Value: isUnread}
	delete(row, arrived)
	w.put(row)
	return messages
}

func rowWithRev(row rows.Item) rows.Item {
	row[rows.Rev] = rows.Text("made up")
	return row
}

// Out of spam with mail that the person missed, the thread is found again, as after any other move out of it.
func TestOutOfSpamWithWhatWasNotSeen(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.arrives("c", start, false).ThreadID
		w.one("k1", Change{Thread: id, Place: "spam", Arrived: 1})
		if more := w.arrives("c", start.Add(time.Minute), false); more.ThreadID != id {
			t.Fatal("more from the same sender started a thread")
		}
		if got := w.one("k2", Change{Thread: id, Place: "archive", Arrived: 1}); got.Place != "inbox" {
			t.Errorf("it is in %s", got.Place)
		}
		if next := w.arrives("c", start.Add(2*time.Minute), false); next.ThreadID != id {
			t.Error("the conversation goes on elsewhere")
		}
		w.check(1, id)
	})
}

// With more than the most, the thread stays where it is, and no key is pointed.
func TestTooMuchThatWasNotSeen(t *testing.T) {
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	id := w.told(start, true, "a", "z").ThreadID
	message := w.row(rows.MessageKey("a1", w.membersOf(id)[0]))
	for n := range maxMissed {
		name := "m" + strconv.Itoa(n)
		maps.Copy(message, rows.MessageKey("a1", name))
		message[arrived] = rows.Number(int64(n + 2))
		w.put(message)
		member := rowWithRev(rows.MessageInThread("a1", id, name, start.Add(time.Duration(n)*time.Minute)))
		member[arrived] = message[arrived]
		w.put(member)
	}
	thread := w.row(rows.ThreadKey("a1", id))
	thread[arrived] = rows.Number(maxMissed + 1)
	w.put(thread)
	if got := w.do("k1", Change{Thread: id, Place: "now", Arrived: 0})[0]; !got.Conflict || got.Thread.Place != "spam" {
		t.Error("the thread moved")
	}
	if n := len(w.keys()); n != 0 {
		t.Errorf("there are %d keys", n)
	}
	// One fewer will do. They are suspect, so the rules put the thread back.
	if got := w.do("k2", Change{Thread: id, Place: "now", Arrived: 1})[0]; got.Conflict || got.Thread.Labels[0].By != "suspect-mail" {
		t.Errorf("the result is %+v", got)
	}
}

// A repeat that comes after another move must not undo that.
func TestARepeatOfAMove(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		w.one("k1", Change{Thread: id, Place: "trash", Arrived: 1})
		w.one("k2", Change{Thread: id, Place: "now", Arrived: 1})
		w.one("k3", Change{Thread: id, Place: "spam", Arrived: 1})
		if got := w.one("k2", Change{Thread: id, Place: "now", Arrived: 1}); got.Place != "spam" {
			t.Errorf("the thread is in %s", got.Place)
		}
		for name, c := range map[string]Change{
			"another place": {Thread: id, Place: "desk", Arrived: 1}, "another arrived": {Thread: id, Place: "now", Arrived: 2},
			"to read it": {Thread: id, Read: new(true), Arrived: 1},
		} {
			if _, err := w.modifier().Do(t.Context(), "k2", []Change{c}); !errors.Is(err, repeats.ErrKeyUsed) {
				t.Errorf("%s: the error is %v", name, err)
			}
		}
		w.check(1, id)
	})
}

// A key is known for a day, so the hash of a request must stay the same from one version of core to the next.
func TestTheHashOfAChange(t *testing.T) {
	hash, err := hashOf([]Change{{Thread: "t1", Read: new(true), Arrived: 5}, {Thread: "t2", Arrived: 5}, {Thread: "t3", Place: "now", Arrived: 6}})
	// It is the SHA-256 of this, where the number of t2 counts for nothing, as it is marked unread.
	want := sha256.Sum256([]byte(`{"Call":"threads:modify","Threads":[{"Thread":"t1","Read":true,"Arrived":5},` +
		`{"Thread":"t2","Read":false,"Arrived":0},{"Thread":"t3","Place":"now","Read":false,"Arrived":6}]}`))
	if err != nil || !bytes.Equal(hash, want[:]) {
		t.Errorf("the hash is %x: %v", hash, err)
	}
}

func TestNewMailBringsAThreadBack(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		for i, place := range places() {
			at := start.Add(time.Duration(i) * time.Hour)
			c := "c" + place
			stored := w.said(c, in, at)
			id := stored.ThreadID
			w.one("m"+c, Change{Thread: id, Place: place, Arrived: 1})
			next := w.said(c, in, at.Add(time.Minute))
			thread := w.row(rows.ThreadKey(w.account, id))
			switch place {
			case "spam":
				if next.ThreadID == id || lists.Place(thread) != "spam" {
					t.Error("a message joined a thread in spam, or moved it")
				}
				if last := w.said(c, in, at.Add(2*time.Minute)); last.ThreadID != next.ThreadID {
					t.Error("the conversation doesn't carry on in the new thread")
				}
			case "inbox", "now":
				if next.ThreadID != id || lists.Place(thread) != place {
					t.Errorf("%s: a thread left it", place)
				}
			default:
				shown, err := lists.Show(w.account, thread)
				if err != nil {
					t.Fatal(err)
				}
				to, by := "now", "answers"
				if place == "archive" || place == "trash" {
					to, by = "inbox", "back-again"
				}
				if next.ThreadID != id || shown.Place != to || shown.Labels[0].By != by || shown.Labels[0].From != place {
					t.Errorf("%s: the thread's labels are %+v", place, shown.Labels)
				}
			}
		}
	})
}

// told stores a message with these keys, from ana and to me. A suspect one points none.
func (w *world) told(at time.Time, suspect bool, own string, joins ...string) intake.Committed {
	w.Helper()
	return w.Store(contract.Content{Display: contract.Display{Text: "Hello"}, Text: contract.Text{Body: "Hello", Full: "Hello"}},
		func(e *contract.Envelope, _ *[]intake.File) {
			e.SortAt, e.Variables = at, map[string]any{contract.VariableSuspect: suspect}
			e.Threading = contract.Threading{Own: own, Joins: joins, Weak: &contract.Weak{Key: "s", WithinDays: 30, Search: own == ""}}
			e.Participants = []contract.Participant{
				{Role: contract.RoleFrom, Address: contract.Address{Kind: "madeup", Value: "ana@madeup.example"}},
			}
		})
}

// Nothing leads to a message that was suspect. Once somebody moves its thread out, answers find it, by any of its keys.
func TestOutOfSpamAThreadIsFound(t *testing.T) {
	for name, by := range map[string]struct {
		own   string
		joins []string
	}{
		"its own key":                     {"b", []string{"a"}},
		"the key of one that it answers":  {"b", []string{"z"}},
		"that of one that comes late":     {"z", nil},
		"a weak key, as it has no others": {"", nil},
	} {
		for _, from := range []string{"spam", "trash"} {
			t.Run(name+" from "+from, func(t *testing.T) {
				everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
					id := w.told(start, true, "a", "z").ThreadID
					if n := len(w.keys()); n != 0 {
						t.Fatalf("a suspect message pointed %d keys", n)
					}
					w.one("k1", Change{Thread: id, Place: "spam", Arrived: 1})
					w.one("k2", Change{Thread: id, Place: from, Arrived: 1})
					if n := len(w.keys()); n != 0 {
						t.Fatalf("%d keys lead to a thread in %s", n, from)
					}
					w.one("k3", Change{Thread: id, Place: "now", Arrived: 1})
					w.check(1, id)
					if got := w.told(start.Add(time.Minute), false, by.own, by.joins...); got.ThreadID != id {
						t.Error("the answer is in another thread")
					}
				})
			})
		}
	}
}

// keys are the rows of the keys that these tests use.
func (w *world) keys() (found []rows.Item) {
	w.Helper()
	for _, key := range []string{"a", "b", "z"} {
		found = append(found, w.partition(text(rows.StrongKey(w.account, "madeup", key)[rows.PK])[len("A#"+w.account+"#"):])...)
	}
	return append(found, w.partition(text(rows.WeakKey(w.account, "madeup", "s")[rows.PK])[len("A#"+w.account+"#"):])...)
}

// While a thread was in spam its conversation went on in another. That one keeps the keys.
func TestOutOfSpamAThreadTakesNoKeys(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		w.one("k1", Change{Thread: id, Place: "spam", Arrived: 1})
		other := w.said("c", in, start.Add(time.Minute)).ThreadID
		if other == id {
			t.Fatal("the message joined the thread in spam")
		}
		w.one("k2", Change{Thread: id, Place: "inbox", Arrived: 1})
		if got := w.said("c", in, start.Add(2*time.Minute)); got.ThreadID != other {
			t.Error("the conversation went back to the first thread")
		}
		w.check(2, id, other)
	})
}

// Not even its own message's key, if an answer in another thread reserved it. A forged message could have any key.
func TestOutOfSpamAThreadTakesNoReservedKey(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.told(start, true, "a").ThreadID
		w.one("k1", Change{Thread: id, Place: "spam", Arrived: 1})
		other := w.told(start.Add(time.Minute), false, "b", "a").ThreadID
		w.one("k2", Change{Thread: id, Place: "inbox", Arrived: 1})
		if key := w.keyOfMessage("a"); other == id || text(key["thread"]) != other {
			t.Error("the key doesn't lead to the thread of the answer")
		}
		w.check(2, id, other)
	})
}

// Each of 100 messages can have 12 keys. They need several transactions, and each fits.
func TestTheMostKeysFitInTransactions(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := newWorld(t, "a1", table)
	id := w.told(start, true, "a0").ThreadID
	message := w.row(rows.MessageKey("a1", w.membersOf(id)[0]))
	for n := range 101 {
		joins := []types.AttributeValue{rows.Text("a0")}
		for j := range 9 {
			joins = append(joins, rows.Text(fmt.Sprintf("j%d-%d", n, j)))
		}
		message["threading"] = &types.AttributeValueMemberM{Value: rows.Item{
			"own": rows.Text("a" + strconv.Itoa(n)), "joins": &types.AttributeValueMemberL{Value: joins},
			"weak": &types.AttributeValueMemberM{Value: rows.Item{"key": rows.Text("s")}},
		}}
		name := "m" + strconv.Itoa(n)
		for name, value := range rows.MessageKey("a1", name) {
			message[name] = value
		}
		w.put(message)
		w.put(rows.MessageInThread("a1", id, name, start.Add(-time.Duration(n)*time.Minute)))
	}
	w.one("k1", Change{Thread: id, Place: "spam", Arrived: 1})
	had := len(table.Requests())
	w.one("k2", Change{Thread: id, Place: "inbox", Arrived: 1})
	sizes := transactions(table.Requests()[had:])
	// The newest 100 messages here are a0 itself and m0 to m98. They share a0 and s, and m0's own is a0 too.
	keys := 1 + 98 + 99*9 + 1
	if want := keys/90 + 2; len(sizes) != want || slices.Max(sizes) != 92 {
		t.Errorf("the transactions have %v rows, and there are not %d of them", sizes, want)
	}
	if w.keyOfMessage("a0")["reserved"] != nil || w.keyOfMessage("a98")["reserved"] != nil || w.keyOfMessage("j98-0")["reserved"] == nil {
		t.Error("a key isn't its own message's, or another's isn't reserved")
	}
}

func (w *world) membersOf(thread string) (ids []string) {
	w.Helper()
	for _, row := range w.partition("T#" + thread) {
		if sort := text(row[rows.SK]); sort != "META" {
			id, err := messageAt(sort[len("M#"):])
			if err != nil {
				w.Fatal(err)
			}
			ids = append(ids, id)
		}
	}
	return ids
}

// These are the most rows that moving can change: no two threads share a month, and all are unread. DynamoDB takes 100.
func TestTheMostMovesFitInATransaction(t *testing.T) {
	for _, tc := range [][2]string{{"inbox", "archive"}, {"inbox", "trash"}, {"spam", "inbox"}, {"trash", "spam"}} {
		table := dynamotest.NewTable(t, dynamotest.Faults{})
		w := newWorld(t, "a1", table)
		var there, moves []Change
		var ids []string
		for n := range 10 {
			at := time.Date(2026, time.Month(n+1), 1, 0, 0, 0, 0, time.UTC)
			id := w.said("c"+strconv.Itoa(n), in, at).ThreadID
			ids = append(ids, id)
			there = append(there, Change{Thread: id, Place: tc[0], Arrived: 1})
			moves = append(moves, Change{Thread: id, Place: tc[1], Read: new(false), Arrived: 1})
		}
		w.do("k1", there...)
		had := len(table.Requests())
		w.do("k2", moves...)
		// The key, the log, the rules, and for each thread: itself, and a row and a month in each of up to four lists.
		if got := transactions(table.Requests()[had:]); len(got) != 1 || got[0] > 93 {
			t.Errorf("%s to %s: the transactions have %v rows, not at most 93 in one", tc[0], tc[1], got)
		}
		w.check(10, ids...)
	}
}

// The other half of the done-when: after random moves at once, while messages arrive, threads are marked, and timers are set and
// cleared, each thread is in exactly one place, and has one timer at most. The lists agree, and no message is where nobody would see it.
func TestRandomMovesAtOnce(t *testing.T) {
	everywhere(t, dynamotest.Faults{Conflict: 0.05}, func(t *testing.T, w *world) {
		seed := uint64(time.Now().UnixNano())
		t.Logf("the seed is %d", seed)
		const conversations, people, messages = 4, 6, 12
		var ids sync.Map // every thread that there is
		var known [conversations]string
		for c := range conversations {
			known[c] = w.said("c"+strconv.Itoa(c), in, start).ThreadID
			ids.Store(known[c], true)
		}
		done := make(chan struct{})
		var group sync.WaitGroup
		for person := range people {
			random := rand.New(rand.NewPCG(seed, uint64(person)))
			group.Go(func() {
				for n := 0; ; n++ {
					select {
					case <-done:
						return
					default:
					}
					var changes []Change
					for _, c := range random.Perm(conversations)[:2] {
						// Some know of every message so far, and some only of the first few.
						change := Change{Thread: known[c], Arrived: 1 + random.Int64N(messages+1)}
						if random.IntN(4) == 0 {
							change.Read = new(random.IntN(2) == 0)
						} else {
							change.Place = places()[random.IntN(len(places()))]
						}
						switch random.IntN(4) {
						case 0, 1:
							change.Timer = until([]string{friday, saturday}[random.IntN(2)])
						case 2:
							change.ClearTimer = true
						}
						changes = append(changes, change)
					}
					key := fmt.Sprintf("p%d-%d", person, n)
					if _, err := w.modifier().Do(t.Context(), key, changes); err != nil && !errors.Is(err, commit.ErrConflict) {
						t.Error(err)
						return
					}
				}
			})
		}
		random := rand.New(rand.NewPCG(seed, people))
		for n := range messages {
			for c := range conversations {
				var direction contract.Direction = in
				if random.IntN(5) == 0 {
					direction = out
				}
				ids.Store(w.said("c"+strconv.Itoa(c), direction, start.Add(time.Duration(n+1)*time.Minute)).ThreadID, true)
			}
		}
		close(done)
		group.Wait()

		var all []string
		unread, count := 0, 0
		ids.Range(func(id, _ any) bool {
			all = append(all, id.(string))
			thread := w.row(rows.ThreadKey(w.account, id.(string)))
			if is(thread["unread"]) {
				unread++
			}
			shown, err := lists.Show(w.account, thread)
			if err != nil {
				t.Fatal(err)
			}
			count += int(shown.Count)
			return true
		})
		if count != conversations*(messages+1) {
			t.Errorf("the threads have %d messages", count)
		}
		w.check(unread, all...)
	})
}

// A message arrives at the moment that its thread is moved, many times over. Whichever is first, the message isn't hidden:
// it is in the inbox, or the move was made by somebody who knew of it.
func TestAMessageAndAMoveAtOnce(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		for n := range 40 {
			c, place := "c"+strconv.Itoa(n), []string{"archive", "trash", "spam"}[n%3]
			id := w.said(c, in, start).ThreadID
			var group sync.WaitGroup
			group.Go(func() {
				time.Sleep(time.Duration(rand.IntN(20)) * time.Millisecond)
				if _, err := w.modifier().Do(t.Context(), c, []Change{{Thread: id, Place: place, Arrived: 1}}); err != nil {
					t.Error(err)
				}
			})
			stored := w.said(c, in, start.Add(time.Minute))
			group.Wait()
			if got := lists.Place(w.row(rows.ThreadKey(w.account, stored.ThreadID))); got != "inbox" {
				t.Errorf("the message is in %s", got)
			}
		}
	})
}

// A move that crosses mail goes by the account's own rules, with those that are off left out, and gives an account that has
// none its copy, once for all the threads of the request.
func TestAMoveGoesByTheAccountsRules(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		var changes []Change
		for i := range 20 { // more than fit in a piece
			conversation := "c" + strconv.Itoa(i)
			id := w.arrives(conversation, start, false).ThreadID
			w.arrives(conversation, start.Add(time.Minute), false)
			changes = append(changes, Change{Thread: id, Place: "archive", Arrived: 1})
		}
		archive := func(key, place string) {
			w.Helper()
			for i, got := range w.do(key, changes...) {
				if got.Conflict || got.Thread.Place != place {
					t.Fatalf("thread %d is in %s, and not in %s", i, got.Thread.Place, place)
				}
			}
		}
		for _, row := range w.partition("RULES") {
			w.Remove(rows.Item{rows.PK: row[rows.PK], rows.SK: row[rows.SK]})
		}
		archive("first", "inbox") // "Back again" is on
		if n := len(w.partition("RULES")); n != len(rules.Starting)+1 {
			t.Errorf("there are %d rows of rules", n)
		}

		var own []ownrules.Rule
		for _, r := range rules.Starting {
			one := ownrules.Of(r.Rule)
			if r.ID == "back-again" {
				one.Enabled = new(false)
			}
			own = append(own, one)
		}
		items, err := ownrules.Items(w.account, own)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			w.put(rowWithRev(item))
		}
		archive("second", "archive")
	})
}

// "A rule that archives" in the checks of architecture/README.md, for a move that crosses its mail.
func TestAMoveThatCrossesMailThatARuleArchives(t *testing.T) {
	value := func(name string) any { return map[string]any{"ref": name} }
	place := func(id string) any { return map[string]any{"id": id} }
	for name, c := range map[string]struct {
		unless []any // the places that it leaves a thread in
		to, by string
	}{
		"it looks first": {[]any{place("inbox"), place("now"), place("desk")}, "desk", lists.ByYou},
		"it doesn't":     {nil, "archive", "mine"},
	} {
		t.Run(name, func(t *testing.T) {
			everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
				steps := []ownrules.Step{
					{Run: "message", Args: map[string]any{"message": value("trigger.message")}},
					{Run: "thread", Args: map[string]any{"thread": value("message.thread")}},
					{If: []any{"message.automatic", "is", []any{true}}},
				}
				if c.unless != nil {
					steps = append(steps, ownrules.Step{If: []any{"thread.place", "isNot", c.unless}})
				}
				steps = append(steps, ownrules.Step{Do: "moveThread", Args: map[string]any{"thread": value("message.thread"), "place": place("archive")}})
				_, err := ownrules.NewChanger(w.client, threadstest.Table, w.account, "u1", commit.Nobody).Create(t.Context(), "k",
					ownrules.Rule{ID: "mine", When: ownrules.Arrives, Name: "Mine", Steps: steps}, ownrules.Position{Before: "answers"})
				if err != nil {
					t.Fatal(err)
				}
				id := w.arrives("c", start, false).ThreadID
				w.arrives("c", start.Add(time.Minute), true) // which the rule is for
				if got := w.one("k1", Change{Thread: id, Place: "desk", Arrived: 1}); got.Place != c.to || got.Labels[0].By != c.by {
					t.Errorf("the thread is in %s, by %s", got.Place, got.Labels[0].By)
				}
				w.arrives("c", start.Add(2*time.Minute), false) // which it isn't for
				if got := w.one("k2", Change{Thread: id, Place: "archive", Arrived: 2}); got.Place != "inbox" || got.Labels[0].By != "back-again" {
					t.Errorf("after a message that it isn't for, the thread is in %s, by %s", got.Place, got.Labels[0].By)
				}
				w.check(1, id)
			})
		})
	}
}
