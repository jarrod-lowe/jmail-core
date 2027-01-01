package modify

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func (w *world) changer() *ownlabels.Changer {
	return ownlabels.New(w.client, threadstest.Table, w.account, "u1", commit.Nobody)
}

// makes makes labels of the account's own, and gives their IDs.
func (w *world) makes(count int) []string {
	w.Helper()
	for range count {
		name := "label " + strconv.Itoa(len(w.labels))
		label, err := w.changer().Create(w.Context(), name[len("label "):]+"-label", name)
		if err != nil {
			w.Fatal(err)
		}
		w.labels = append(w.labels, label.ID)
	}
	return w.labels[len(w.labels)-count:]
}

func (w *world) deletes(id string) {
	w.Helper()
	if err := w.changer().Delete(w.Context(), id); err != nil {
		w.Fatal(err)
	}
}

// on are the IDs of a thread's labels, less its place.
func on(thread lists.Thread) (ids []string) {
	for _, l := range thread.Labels {
		if l.ID != thread.Place {
			ids = append(ids, l.ID)
		}
	}
	return ids
}

func TestPuttingLabelsOnAndTakingThemOff(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		ids := w.makes(2)
		id := w.said("c", in, start).ThreadID
		got := w.one("k1", Change{Thread: id, PutOn: []string{ids[0], "flagged"}})
		if want := []string{"flagged", ids[0]}; !slices.Equal(on(got), want) {
			t.Fatalf("the labels are %q", on(got))
		}
		for _, l := range got.Labels {
			if l.ID != "inbox" && (l.By != "you" || l.From != "" || time.Since(l.At).Abs() > time.Minute) {
				t.Errorf("the entry is %+v", l)
			}
		}
		w.check(1, id)
		// Nothing changes for one that is on already, or that isn't on.
		same := w.one("k2", Change{Thread: id, PutOn: []string{ids[0]}, TakeOff: []string{ids[1]}})
		if !reflect.DeepEqual(same, got) {
			t.Errorf("the thread changed to %+v", same)
		}
		// All in one change. The person didn't know of a message, which matters only to the rest of it.
		got = w.one("k3", Change{Thread: id, Place: "archive", Read: new(true), Arrived: 1, PutOn: []string{ids[1]}, TakeOff: []string{"flagged", ids[0]}})
		if !slices.Equal(on(got), ids[1:]) || got.Place != "archive" || got.Unread {
			t.Errorf("the thread is %+v", got)
		}
		w.check(0, id)
		w.said("c", in, start.Add(time.Minute))
		if got = w.one("k4", Change{Thread: id, TakeOff: []string{ids[1]}}); on(got) != nil || got.Place != "inbox" || !got.Unread {
			t.Errorf("the thread is %+v", got)
		}
		w.check(1, id)
		if n := len(w.timesChanged()); n != 1 || w.timesChanged()[id] != 3 {
			t.Errorf("the thread changed %d times, not 3", w.timesChanged()[id])
		}
	})
}

// A thread keeps its labels in trash and spam, is in none of their lists there, and is back in them when it leaves.
func TestLabelsInTrashAndSpam(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		label := w.makes(1)[0]
		id := w.said("c", in, start).ThreadID
		w.one("k0", Change{Thread: id, PutOn: []string{label, "flagged"}})
		for i, place := range []string{"trash", "spam"} {
			key := strconv.Itoa(i)
			if got := w.one("in"+key, Change{Thread: id, Place: place, Arrived: 1}); len(on(got)) != 2 {
				t.Errorf("%s: the labels are %q", place, on(got))
			}
			w.check(1, id)
			w.one("off"+key, Change{Thread: id, TakeOff: []string{"flagged"}})
			w.one("on"+key, Change{Thread: id, PutOn: []string{"flagged"}})
			w.check(1, id)
			for _, list := range []string{label, "flagged"} {
				page, err := lists.Read(t.Context(), w.client, threadstest.Table, w.account, list, "")
				if err != nil || len(page.Threads) != 0 {
					t.Errorf("%s: a thread is in the list of its label: %v", place, err)
				}
			}
			if got := w.one("out"+key, Change{Thread: id, Place: "inbox", Arrived: 1}); len(on(got)) != 2 {
				t.Errorf("out of %s the labels are %q", place, on(got))
			}
			w.check(1, id)
		}
		page, err := lists.Read(t.Context(), w.client, threadstest.Table, w.account, label, "")
		if err != nil || len(page.Threads) != 1 || page.Threads[0].ID != id {
			t.Errorf("the thread isn't back in the list of its label: %v", err)
		}
	})
}

// A new message leaves the labels on, also if it moves the thread, and so does another delivery of one.
func TestANewMessageKeepsTheLabels(t *testing.T) {
	for _, place := range []string{"inbox", "archive", "trash"} {
		t.Run(place, func(t *testing.T) {
			everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
				label := w.makes(1)[0]
				id := w.said("c", in, start).ThreadID
				w.one("k1", Change{Thread: id, Place: place, Arrived: 1, PutOn: []string{label, "flagged"}})
				if next := w.said("c", in, start.Add(40*24*time.Hour)); next.ThreadID != id { // in another month
					t.Fatal("the message is in another thread")
				}
				shown, err := lists.Show(w.account, w.row(rows.ThreadKey(w.account, id)))
				if err != nil || len(on(shown)) != 2 || shown.Place != "inbox" {
					t.Errorf("the thread is %+v: %v", shown, err)
				}
				w.check(1, id)
				// A move for which the rules run again keeps them too.
				if got := w.one("k2", Change{Thread: id, Place: "archive", Arrived: 1}); len(on(got)) != 2 || got.Place != "inbox" {
					t.Errorf("the thread is %+v", got)
				}
				w.check(1, id)
			})
		})
	}
}

// What a person takes off, no rule puts back, until the person does.
func TestByHandWinsOverRules(t *testing.T) {
	put := func(action string) rules.Rule {
		ref := func(name string) any { return map[string]any{"ref": name} }
		message := map[string]any{"message": ref("trigger.message")}
		return rules.Rule{ID: "r", When: ownrules.Arrives, Steps: []rules.Step{
			{Run: "findThread", Args: message},
			{Do: "joinThread", Args: map[string]any{"message": ref("trigger.message"), "thread": ref("findThread.thread")}},
			{Do: action, Args: map[string]any{"thread": ref("joinThread.thread"), "label": map[string]any{"id": "flagged"}}},
		}}
	}
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	has := func(rule rules.Rule) {
		t.Helper()
		items, err := ownrules.Items(w.account, []ownrules.Rule{ownrules.Of(rule)})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			w.put(rowWithRev(item))
		}
	}
	has(put("labelThread"))
	id := w.said("c", in, start).ThreadID
	next := func(want ...string) {
		t.Helper()
		w.said("c", in, start.Add(time.Minute))
		shown, err := lists.Show(w.account, w.row(rows.ThreadKey(w.account, id)))
		if err != nil || !slices.Equal(on(shown), want) {
			t.Errorf("the labels are %q, not %q: %v", on(shown), want, err)
		}
	}
	next("flagged")
	w.one("k1", Change{Thread: id, TakeOff: []string{"flagged"}})
	next()
	w.one("k2", Change{Thread: id, PutOn: []string{"flagged"}})
	has(put("unlabelThread"))
	next("flagged")
}

func TestTheMostLabels(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		ids := w.makes(11)
		id, other := w.said("c", in, start).ThreadID, w.said("d", in, start).ThreadID
		w.one("k1", Change{Thread: id, PutOn: append(slices.Clone(ids[:9]), "flagged")}) // which doesn't count
		w.deletes(ids[0])                                                                // which still does
		before := w.row(rows.ThreadKey(w.account, id))
		changes := []Change{
			{Thread: id, Place: "archive", Read: new(true), Arrived: 1, TakeOff: []string{"flagged"}, PutOn: ids[9:10]},
			{Thread: other, PutOn: ids[9:10]},
		}
		for _, what := range []string{"first", "repeat"} {
			got := w.do("k2", changes...)
			if !got[0].TooManyLabels || got[0].Conflict || got[0].Thread == nil || got[0].Thread.Rev != text(before[rows.Rev]) {
				t.Errorf("%s: the result is %+v", what, got[0])
			}
			if got[1].TooManyLabels || len(on(*got[1].Thread)) != 1 {
				t.Errorf("%s: the other's result is %+v", what, got[1])
			}
		}
		w.check(2, id, other)
		// One for another is fine. That is the most rows for one thread, and it fits.
		if got := w.one("k3", Change{Thread: id, TakeOff: ids[:2], PutOn: ids[9:]}); len(on(got)) != 10 {
			t.Errorf("the labels are %q", on(got))
		}
		w.check(2, id, other)
	})
}

// All that a thread can have is swapped, its timer too, with a move and a mark: the most rows that one thread can need.
func TestTheMostRowsOfOneThread(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := newWorld(t, "a1", table)
	ids := w.makes(18)
	first, second := w.said("c", in, start).ThreadID, w.said("d", in, start.Add(-60*24*time.Hour)).ThreadID
	w.do("k1", forEach([]string{first, second}, Change{PutOn: ids[:9], Timer: until("2027-01-08")})...)
	had := len(table.Requests())
	w.do("k2", forEach([]string{first, second}, Change{
		Place: "archive", Read: new(true), Arrived: 1, PutOn: append(slices.Clone(ids[9:]), "flagged"), TakeOff: ids[:9], Timer: until("2027-01-09"),
	})...)
	// The key, the log, the rules, 9 labels, the thread, a row and a month in each of 23 lists, and the old time and the new one.
	if got := transactions(table.Requests()[had:]); !slices.Equal(got, []int{61, 61}) {
		t.Errorf("the transactions have %v rows", got)
	}
	w.check(0, first, second)
}

// Putting one label on many threads costs one more row for each piece.
func TestALabelOnAHundredThreads(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := newWorld(t, "a1", table)
	label := w.makes(1)[0]
	ids := w.many(100)
	had := len(table.Requests())
	changes := forEach(ids, Change{PutOn: []string{label}})
	w.do("k1", changes...)
	sizes := transactions(table.Requests()[had:])
	if slices.Max(sizes) > 100 || len(sizes) != 10 {
		t.Errorf("the transactions have %v rows", sizes)
	}
	w.do("k1", changes...)
	w.changedOnce(ids...)
	w.check(100, ids...)
}

func wrongLabels(t *testing.T, what string, err error, want ...LabelAt) {
	t.Helper()
	var wrong *LabelError
	if !errors.As(err, &wrong) || !slices.Equal(wrong.Labels, want) {
		t.Errorf("%s: the error is %#v", what, err)
	}
}

func TestLabelsThatAreNotThere(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		ids := w.makes(3)
		none := "lb_" + strings.Repeat("a", 26)
		id, other := w.said("c", in, start).ThreadID, w.said("d", in, start).ThreadID
		put := Change{Thread: id, PutOn: ids[:2]}
		w.one("k1", put)
		w.deletes(ids[0])
		before := len(w.changesOf())
		// Nothing is saved, not even what comes before.
		_, err := w.modifier().Do(t.Context(), "k2", []Change{
			{Thread: other, PutOn: ids[1:2]}, {Thread: id, PutOn: []string{"flagged", none, ids[0]}, TakeOff: []string{ids[1], none}},
		})
		wrongLabels(t, "two that aren't there, and a deleted one", err, LabelAt{1, true, 1}, LabelAt{1, true, 2}, LabelAt{1, false, 1})
		_, err = w.modifier().Do(t.Context(), "k2", []Change{put}) // the key is free, and it is on the thread already
		wrongLabels(t, "a deleted one", err, LabelAt{0, true, 0})
		if n := len(w.changesOf()); n != before {
			t.Errorf("%d changes were made", n-before)
		}

		// A repeat of what was done before the label was deleted isn't wrong.
		if got := w.one("k1", put); len(on(got)) != 2 {
			t.Errorf("the repeat has the labels %q", on(got))
		}
		if got := w.one("k3", Change{Thread: id, TakeOff: ids[:1]}); !slices.Equal(on(got), ids[1:2]) {
			t.Errorf("the deleted one isn't off: %q", on(got))
		}
		w.check(2, id, other)
	})
}

// The label is deleted after the request was checked, and before a piece is saved. That piece isn't, and doesn't go by what it
// had read.
func TestALabelThatGoesMeanwhile(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	var w *world
	var label string
	armed, sent := false, 0
	w = newWorld(t, "a1", dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if armed && r.Operation == "TransactWriteItems" {
			if sent++; sent == 2 {
				armed = false
				w.deletes(label)
			}
		}
		return table.Answer(r)
	}))
	label = w.makes(1)[0]
	ids := w.many(20)
	changes := forEach(ids, Change{PutOn: []string{label}})
	armed = true
	_, err := w.modifier().Do(t.Context(), "k1", changes)
	saved := len(w.timesChanged())
	if saved == 0 || saved == 20 {
		t.Fatalf("%d threads are saved, not those of one piece", saved)
	}
	wrongLabels(t, "the first of the second piece", err, LabelAt{saved, true, 0})
	w.check(20, ids...)

	// The rest works once the label is back.
	if _, err := w.changer().Restore(t.Context(), label, ""); err != nil {
		t.Fatal(err)
	}
	w.do("k1", changes...)
	w.changedOnce(ids...)
	w.check(20, ids...)
}

func TestTheHashHasTheLabels(t *testing.T) {
	seen := map[string]Change{}
	for _, c := range []Change{
		{Read: new(false)}, {PutOn: []string{"flagged"}}, {TakeOff: []string{"flagged"}}, {PutOn: []string{"flagged"}, Read: new(false)},
		{PutOn: []string{"flagged"}, Read: new(true)}, {PutOn: []string{"flagged"}, Place: "now"}, {Place: "now"},
		{Timer: until("2027-01-08")}, {Timer: until("2027-01-09")}, {Timer: until("2027-01-08"), Read: new(false)}, {Timer: until("2027-01-08"), Place: "now"},
		{Timer: timerAt(start, map[string]any{"it": "a"})}, {Timer: timerAt(start, map[string]any{"it": rules.ID("a")})}, {Timer: timerAt(start, nil)},
		{ClearTimer: true}, {ClearTimer: true, Read: new(false)}, {ClearTimer: true, Place: "now"},
	} {
		hash, err := hashOf([]Change{c})
		if err != nil {
			t.Fatal(err)
		}
		if other, there := seen[string(hash)]; there {
			t.Errorf("%+v has the hash of %+v", c, other)
		}
		seen[string(hash)] = c
	}
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	id := w.said("c", in, start).ThreadID
	w.one("k1", Change{Thread: id, PutOn: []string{"flagged"}})
	if _, err := w.modifier().Do(t.Context(), "k1", []Change{{Thread: id, TakeOff: []string{"flagged"}}}); !errors.Is(err, repeats.ErrKeyUsed) {
		t.Errorf("the error is %v", err)
	}
}

// Labels go on and off, threads move, messages arrive and a label is deleted, all at once. In the end the lists agree.
func TestRandomLabelsAtOnce(t *testing.T) {
	everywhere(t, dynamotest.Faults{Conflict: 0.05}, func(t *testing.T, w *world) {
		seed := uint64(time.Now().UnixNano())
		t.Logf("the seed is %d", seed)
		labels := append(slices.Clone(w.makes(3)), "flagged")
		threads := []string{w.arrives("c0", start, false).ThreadID, w.arrives("c1", start, false).ThreadID}
		done := make(chan struct{})
		var group sync.WaitGroup
		for person := range 4 {
			random := rand.New(rand.NewPCG(seed, uint64(person)))
			group.Go(func() {
				for n := 0; ; n++ {
					select {
					case <-done:
						return
					default:
					}
					var changes []Change
					for _, id := range threads {
						order := random.Perm(len(labels))
						c := Change{Thread: id, PutOn: []string{labels[order[0]]}, TakeOff: []string{labels[order[1]]}, Arrived: 100}
						if random.IntN(3) == 0 {
							c.Place, c.Read = []string{"archive", "trash", "inbox"}[random.IntN(3)], new(false) // or to archive would mark it read
						}
						changes = append(changes, c)
					}
					_, err := w.modifier().Do(t.Context(), strconv.Itoa(person)+"-"+strconv.Itoa(n), changes)
					var gone *LabelError
					if err != nil && !errors.Is(err, commit.ErrConflict) && !errors.As(err, &gone) {
						t.Error(err)
						return
					}
				}
			})
		}
		for n := range 10 {
			for c := range threads {
				w.arrives("c"+strconv.Itoa(c), start.Add(time.Duration(n+1)*time.Hour), false)
			}
			if n == 5 {
				w.deletes(w.labels[0])
			}
		}
		close(done)
		group.Wait()
		w.check(2, threads...)
	})
}
