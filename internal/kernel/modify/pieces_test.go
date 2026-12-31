package modify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// many stores this many threads, each in another month than the one before, so that a piece has the most rows.
func (w *world) many(count int) (ids []string) {
	w.Helper()
	for n := range count {
		at := time.Date(2024, time.Month(n%30+1), 1+n/30, 0, 0, 0, 0, time.UTC)
		ids = append(ids, w.said("c"+strconv.Itoa(n), in, at).ThreadID)
	}
	return ids
}

func forEach(ids []string, c Change) (changes []Change) {
	for _, id := range ids {
		c.Thread = id
		changes = append(changes, c)
	}
	return changes
}

// timesChanged says how often the log has each thread as changed by the person.
func (w *world) timesChanged() map[string]int {
	w.Helper()
	times := map[string]int{}
	for _, row := range w.changesOf() {
		for _, id := range row["threads"].(*types.AttributeValueMemberL).Value {
			times[text(id)]++
		}
	}
	return times
}

func (w *world) changedOnce(ids ...string) {
	w.Helper()
	times := w.timesChanged()
	for _, id := range ids {
		if times[id] != 1 {
			w.Errorf("a thread changed %d times", times[id])
		}
	}
	if len(times) != len(ids) {
		w.Errorf("%d threads changed, not %d", len(times), len(ids))
	}
}

// failing is a table whose transactions fail when fail says so. It gets how many there were before.
type failing struct {
	*dynamotest.Table
	mu   sync.Mutex
	sent int
	fail func(sent int) bool
}

func newFailing(t *testing.T) (*failing, http.Handler) {
	f := &failing{Table: dynamotest.NewTable(t, dynamotest.Faults{})}
	return f, dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if r.Operation == "TransactWriteItems" {
			f.mu.Lock()
			fails := f.fail != nil && f.fail(f.sent)
			f.sent++
			f.mu.Unlock()
			if fails {
				return http.StatusBadRequest, `{"__type":"com.amazonaws.dynamodb.v20120810#AccessDeniedException"}`
			}
		}
		return f.Answer(r)
	})
}

// from makes transactions fail from the nth from now on. Less than none means that none does.
func (f *failing) from(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sent = 0; n < 0 {
		f.fail = nil
		return
	}
	f.fail = func(sent int) bool { return sent >= n }
}

// The done-when of the step, for threads: 100 of them, with a result for each. Each piece has as many as fit, and clients
// hear of it as it is saved.
func TestAHundredThreads(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := newWorld(t, "a1", table)
	ids := w.many(100)
	had := len(table.Requests())
	var names []string
	for i, got := range w.do("k1", forEach(ids, Change{Read: new(true), Arrived: 1})...) {
		if got.Thread == nil || got.Thread.ID != ids[i] || got.Thread.Unread || got.Conflict {
			t.Errorf("thread %d isn't in its place, or isn't read", i)
		}
		names = append(names, "a1/"+ids[i])
	}
	requests := table.Requests()[had:]
	w.heard.Expect(t, "100 threads", names...)
	w.check(0, ids...)
	w.changedOnce(ids...)

	sizes := transactions(requests)
	// Each thread needs 8 rows here, less the months that some share. So all but the last piece have room for less than that.
	for _, size := range sizes[:len(sizes)-1] {
		if size > 100 || size <= 92 {
			t.Errorf("the transactions have %v rows", sizes)
			break
		}
	}
	if len(sizes) != 9 {
		t.Errorf("there are %d transactions, not 9", len(sizes))
	}
	// For each piece: the request's row, and the threads and messages together.
	if reads := len(requests) - len(sizes); reads != 3*len(sizes) {
		t.Errorf("there are %d reads for %d pieces", reads, len(sizes))
	}
}

// Threads that share their lists' months need fewer rows, so more of them fit.
func TestMoreThreadsFitIfTheyNeedLess(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := newWorld(t, "a1", table)
	var ids []string
	for n := range 40 {
		ids = append(ids, w.said("c"+strconv.Itoa(n), in, start.Add(time.Duration(n)*time.Second)).ThreadID)
	}
	had := len(table.Requests())
	w.do("k1", forEach(ids, Change{Read: new(true), Arrived: 1})...)
	// The key, the log, 3 months, and 5 for each thread.
	if got := transactions(table.Requests()[had:]); !slices.Equal(got, []int{100, 100, 15}) {
		t.Errorf("the transactions have %v rows", got)
	}
	w.check(0, ids...)
}

// The request stops after some pieces. Sent again it does the rest, and doesn't undo what others did since.
func TestARequestCarriesOn(t *testing.T) {
	for _, saved := range []int{0, 1, 3} {
		t.Run(fmt.Sprint(saved), func(t *testing.T) {
			f, handler := newFailing(t)
			w := newWorld(t, "a1", handler)
			ids := w.many(40)
			changes := forEach(ids, Change{Place: "trash", Arrived: 1})
			changes[0].Arrived, changes[39].Arrived = 0, 0 // so these are refused
			f.from(saved)
			if _, err := w.modifier().Do(t.Context(), "k1", changes); err == nil {
				t.Fatal("it didn't fail")
			}
			f.from(-1)
			if n := len(w.changesOf()); n != saved {
				t.Fatalf("%d pieces were saved, not %d", n, saved)
			}
			if saved > 0 {
				if _, err := w.modifier().Do(t.Context(), "k1", changes[1:]); !errors.Is(err, repeats.ErrKeyUsed) {
					t.Fatalf("another request with the key: %v", err)
				}
				w.one("between", Change{Thread: ids[1], Place: "desk", Arrived: 1}) // it is in the first piece
			}
			for _, what := range []string{"carrying on", "a repeat"} {
				for i, got := range w.do("k1", changes...) {
					place, refused := "trash", i == 0 || i == 39
					if refused {
						place = "inbox"
					} else if i == 1 && saved > 0 {
						place = "desk"
					}
					if got.Thread == nil || got.Thread.ID != ids[i] || got.Conflict != refused || got.Thread.Place != place {
						t.Errorf("%s: the result for thread %d is %+v", what, i, got)
					}
				}
			}
			times := w.timesChanged()
			for i, id := range ids {
				want := 1
				if i == 0 || i == 39 {
					want = 0
				} else if i == 1 && saved > 0 {
					want = 2
				}
				if times[id] != want {
					t.Errorf("thread %d changed %d times, not %d", i, times[id], want)
				}
			}
			w.check(40, ids...)
			if row := w.row(rows.RequestKey("a1", "k1")); row["done"] != nil {
				t.Error("the request isn't finished")
			}
		})
	}
}

// Two sends of a request at once share the work, and no piece is made twice.
func TestTwoSendsOfManyThreadsAtOnce(t *testing.T) {
	everywhere(t, dynamotest.Faults{Conflict: 0.05}, func(t *testing.T, w *world) {
		ids := w.many(40)
		changes := forEach(ids, Change{Place: "archive", Read: new(true), Arrived: 1})
		var group sync.WaitGroup
		for range 3 {
			group.Go(func() {
				results, err := w.modifier().Do(t.Context(), "k1", changes)
				if err != nil {
					t.Error(err)
					return
				}
				for i, got := range results {
					if got.Thread == nil || got.Thread.ID != ids[i] || got.Thread.Place != "archive" || got.Thread.Unread {
						t.Errorf("the result for thread %d is %+v", i, got)
					}
				}
			})
		}
		group.Wait()
		w.changedOnce(ids...)
		w.check(0, ids...)
	})
}

// Out of spam, the keys of each thread lead to it again, though the request stops on the way.
func TestManyThreadsComeOutOfSpam(t *testing.T) {
	f, handler := newFailing(t)
	w := newWorld(t, "a1", handler)
	var ids []string
	for n := range 40 {
		ids = append(ids, w.told(start.Add(time.Duration(n)*time.Second), true, "own"+strconv.Itoa(n)).ThreadID)
	}
	w.do("k0", forEach(ids, Change{Place: "spam", Arrived: 1})...)
	out := forEach(ids, Change{Place: "inbox", Arrived: 1})
	f.from(40) // some more than the keys of the first 32 need
	if _, err := w.modifier().Do(t.Context(), "k1", out); err == nil {
		t.Fatal("it didn't fail")
	}
	f.from(-1)
	w.do("k1", out...)
	for n, id := range ids {
		if got := text(w.keyOfMessage("own" + strconv.Itoa(n))["thread"]); got != id {
			t.Errorf("the key of thread %d leads elsewhere", n)
		}
	}
	w.check(40, ids...)
}

// Moving and marking a thread is one change.
func TestAMoveAndAMarkTogether(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		stored := w.said("c", in, start)
		id := stored.ThreadID
		if got := w.one("k1", Change{Thread: id, Place: "archive", Read: new(true), Arrived: 1}); got.Place != "archive" || got.Unread {
			t.Errorf("the thread is %+v", got)
		}
		if !w.isRead(stored.MessageID) || len(w.changesOf()) != 1 {
			t.Error("the message isn't read, or it is more than one change")
		}
		w.check(0, id)
		if got := w.one("k2", Change{Thread: id, Place: "archive", Read: new(false), Arrived: 1}); got.Place != "archive" || !got.Unread {
			t.Errorf("the thread is %+v", got)
		}
		w.check(1, id)
		for name, c := range map[string]Change{
			"only the move": {Thread: id, Place: "archive", Arrived: 1},
			"read":          {Thread: id, Place: "archive", Read: new(true), Arrived: 1},
		} {
			if _, err := w.modifier().Do(t.Context(), "k2", []Change{c}); !errors.Is(err, repeats.ErrKeyUsed) {
				t.Errorf("%s has the hash of another request: %v", name, err)
			}
		}

		// The person didn't know of this message. So a move to trash is refused, and then nothing is marked either.
		unseen := w.said("c", in, start.Add(time.Minute))
		before := w.row(rows.ThreadKey(w.account, id))
		if got := w.do("k3", Change{Thread: id, Place: "trash", Read: new(true), Arrived: 1})[0]; !got.Conflict || got.Thread.Rev != text(before[rows.Rev]) {
			t.Errorf("the result is %+v", got)
		}
		if w.isRead(stored.MessageID) {
			t.Error("the message is read, though the move was refused")
		}
		// To the desk, the rules bring it back for what came. Only what the person knew of is read.
		if got := w.one("k4", Change{Thread: id, Place: "desk", Read: new(true), Arrived: 1}); got.Place != "now" || !got.Unread {
			t.Errorf("the thread is %+v", got)
		}
		if !w.isRead(stored.MessageID) || w.isRead(unseen.MessageID) {
			t.Error("it isn't only the message that was seen that is read")
		}
		w.check(1, id)
	})
}

// The row that core left before step 5.5 has nothing of pieces, as it was there only if everything was saved.
func TestARequestFromBeforePieces(t *testing.T) {
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	ids := w.many(2)
	changes := forEach(ids, Change{Place: "trash", Arrived: 1})
	request, err := hashOf(changes)
	if err != nil {
		t.Fatal(err)
	}
	row := repeats.Row("a1", "k1", request, time.Now())
	row["conflicts"] = listOf([]types.AttributeValue{rows.Text(ids[1])})
	w.put(rowWithRev(row))
	got := w.do("k1", changes...)
	if got[0].Conflict || !got[1].Conflict || got[0].Thread.Place != "inbox" || got[1].Thread.ID != ids[1] {
		t.Errorf("the results are %+v", got)
	}
	if n := len(w.changesOf()); n != 0 {
		t.Errorf("the repeat made %d changes", n)
	}
}

// Near the end of its time a request stops between two pieces, and the next send does the rest.
func TestARequestThatRunsOutOfTime(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	slow := false
	w := newWorld(t, "a1", dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if slow && r.Operation == "TransactWriteItems" {
			time.Sleep(700 * time.Millisecond)
		}
		return table.Answer(r)
	}))
	ids := w.many(20)
	changes := forEach(ids, Change{Read: new(true), Arrived: 1})
	slow = true
	ctx, cancel := context.WithTimeout(t.Context(), enough+600*time.Millisecond)
	defer cancel()
	if _, err := w.modifier().Do(ctx, "k1", changes); !errors.Is(err, ErrUnfinished) {
		t.Fatalf("the error is %v", err)
	}
	slow = false
	if n := len(w.changesOf()); n != 1 {
		t.Fatalf("%d pieces were saved, not 1", n)
	}
	w.do("k1", changes...)
	w.changedOnce(ids...)
	w.check(0, ids...)
}

// A thread that another changes between the read and the write is read again, with the rest of its piece.
func TestAPieceThatLosesOnce(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	var w *world
	var once sync.Once
	var ids []string
	armed := false
	w = newWorld(t, "a1", dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if armed && r.Operation == "TransactWriteItems" {
			once.Do(func() {
				armed = false
				w.one("other", Change{Thread: ids[5], Place: "desk", Arrived: 1})
			})
		}
		return table.Answer(r)
	}))
	ids = w.many(10)
	armed = true
	got := w.do("k1", forEach(ids, Change{Read: new(true), Arrived: 1})...)
	if got[5].Thread.Place != "desk" || got[5].Thread.Unread {
		t.Errorf("the thread that another moved is %+v", got[5].Thread)
	}
	if lists.Place(w.row(rows.ThreadKey("a1", ids[5]))) != "desk" {
		t.Error("the other's move is lost")
	}
	w.check(0, ids...)
}
