package search

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/byaddress"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/titantest"
)

func TestSplit(t *testing.T) {
	all := window{0, 1000}
	each := func(times []int64, vectors int64) (counts []some) {
		for _, at := range times {
			counts = append(counts, some{window{at, at + 1}, vectors})
		}
		return counts
	}
	for name, c := range map[string]struct {
		all    window
		counts []some
		back   int64
		want   []window
		backTo int64
	}{
		"nothing":               {all: all, want: []window{{0, 1000}}},
		"a few":                 {all: all, counts: each([]int64{900, 500}, 50), want: []window{{0, 1000}}},
		"one too many":          {all: all, counts: each([]int64{900, 500, 400}, 50), want: []window{{500, 1000}, {0, 500}}},
		"a long message":        {all: all, counts: each([]int64{900, 500, 400}, 700), want: []window{{900, 1000}, {500, 900}, {0, 500}}},
		"not all counted":       {all: all, counts: each([]int64{900, 500}, 60), back: 450, want: []window{{900, 1000}, {450, 900}}, backTo: 450},
		"counted to the start":  {all: window{600, 1000}, counts: each([]int64{900}, 60), back: 500, want: []window{{600, 1000}}, backTo: 600},
		"some outside the time": {all: window{450, 950}, counts: []some{{window{900, 1000}, 80}, {window{400, 500}, 80}, {window{300, 400}, 80}}, want: []window{{900, 950}, {450, 900}}, backTo: 450},
		"just all":              {all: all, counts: each([]int64{900, 500, 400}, 1000), want: []window{{900, 1000}, {500, 900}, {0, 500}}},
		"too many":              {all: all, counts: each([]int64{900, 500, 400, 300}, 1000), want: []window{{900, 1000}, {500, 900}, {400, 500}}, backTo: 400},
		"too many in a second":  {all: all, counts: each([]int64{900, 500}, 4000), want: []window{{900, 1000}}, backTo: 900},
	} {
		got, backTo := split(c.all, c.counts, c.back)
		if !slices.Equal(got, c.want) || backTo != c.backTo {
			t.Errorf("%s: it gives %v back to %d", name, got, backTo)
		}
	}
}

// Whatever the counts, the windows meet, go back to where they say, and don't have too many vectors unless it is in one count.
func TestSplitLeavesNoGap(t *testing.T) {
	for range 2000 {
		all := window{rand.Int64N(50), 950 + rand.Int64N(100)}
		var counts []some
		for at := int64(1000); at > 0; at -= 1 + rand.Int64N(40) {
			counts = append(counts, some{window{at, at + 1}, 1 + rand.Int64N(120)})
		}
		windows, backTo := split(all, counts, 0)
		end, total := all.to, int64(0)
		for _, w := range windows {
			if w.to != end || w.from >= w.to {
				t.Fatalf("the windows are %v", windows)
			}
			end = w.from
			var in []int64
			for _, c := range counts {
				if c.from >= w.from && c.from < w.to {
					in = append(in, c.vectors)
					total += c.vectors
				}
			}
			var sum int64
			for _, n := range in {
				sum += n
			}
			if len(in) > 1 && sum > inWindow {
				t.Fatalf("a window has %v", in)
			}
		}
		if end != backTo || backTo < all.from || total > inWindows {
			t.Fatalf("they end at %d, and say %d, with %d vectors", end, backTo, total)
		}
	}
}

func sam(name string) contract.Address {
	return contract.Address{Kind: "madeup", Value: name + "@madeup.example"}
}

// count says that a message is from this sender and has so many vectors, both by day and by sender, as intake does.
func (w *world) count(name, message string, at time.Time, vectors int) contract.Envelope {
	w.t.Helper()
	e := contract.Envelope{SortAt: at, Participants: []contract.Participant{{Role: contract.RoleFrom, Address: sam(name)}}}
	if err := byaddress.Add(w.t.Context(), w.search.Rows, threadstest.Table, "a1", message, ".envelope-aa", e, int64(vectors)); err != nil {
		w.t.Fatal(err)
	}
	day := rows.VectorsKey("a1", at)
	w.days[text(day[rows.SK])] += int64(vectors)
	day["vectors"] = rows.Number(w.days[text(day[rows.SK])])
	w.Put(day)
	return e
}

// from puts a message in the index that is from this sender, with so many vectors, all as near.
func (w *world) from(name, message string, at time.Time, near float64, vectors int) {
	w.t.Helper()
	w.put(message, w.count(name, message, at, vectors), near, vectors)
}

func (w *world) put(message string, e contract.Envelope, near float64, vectors int) {
	w.t.Helper()
	m := searchindex.Message{ID: message, Type: "madeup", At: e.SortAt, Text: "tiles", Participants: e.Participants}
	of, all := make([]chunks.Chunk, vectors), make([][]float32, vectors)
	for i := range of {
		of[i], all[i] = chunks.Chunk{Key: fmt.Sprint(i)}, titantest.Near(roof, fmt.Sprint(message, i), near)
	}
	if err := searchindex.Put(w.t.Context(), w.search.Index.Client, "made-up-bucket", "a1", "en", m, of, all); err != nil {
		w.t.Fatal(err)
	}
}

// fill puts in many messages, one an hour back from a time, which are all rather near, and gives the time of the oldest. They
// count for more vectors than they have, which makes the tests faster.
func (w *world) fill(name string, until time.Time, messages, vectors, counted int) time.Time {
	w.t.Helper()
	for i := range messages {
		until = until.Add(-time.Hour)
		id := fmt.Sprintf("filler-%s-%d", name, i)
		w.put(id, w.count(name, id, until, counted), 0.3, vectors)
	}
	return until
}

var late = time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)

// AWS loses the nearest if a filter fits too many, and the windows find it all the same.
func TestABroadFilter(t *testing.T) {
	for name, filter := range map[string]searchindex.Filter{
		"a sender": {From: []contract.Address{sam("sam")}},
		"a time":   {Before: late},
		"both":     {From: []contract.Address{sam("sam"), sam("kim")}, Since: late.AddDate(-1, 0, 0), Before: late},
	} {
		w := newWorld(t)
		w.fill("sam", late, 50, 7, 20)
		message, thread := w.store()
		w.from("sam", message, late.Add(-30*time.Hour-time.Minute), 1, 1)
		found, _, err := w.runWith(roof, filter)
		if want := []string{thread + " M " + message}; err != nil || !found.ByMeaning || !reflect.DeepEqual(shown(found), want) || !found.BackTo.IsZero() {
			t.Errorf("%s: it found %v back to %s, with the error %v", name, shown(found), found.BackTo, err)
		}
		if asked := w.vectors.Asked("QueryVectors"); asked < 11 || asked > 30 {
			t.Errorf("%s: there are %d searches", name, asked)
		}
	}
}

// With a filter that fits few, there is one search by meaning.
func TestANarrowFilter(t *testing.T) {
	w := newWorld(t)
	w.fill("kim", late, 40, 1, 20)
	message, thread := w.store()
	w.from("sam", message, late, 1, 1)
	found, _, err := w.runWith(roof, searchindex.Filter{From: []contract.Address{sam("sam")}})
	if want := []string{thread + " M " + message}; err != nil || !reflect.DeepEqual(shown(found), want) || w.vectors.Asked("QueryVectors") != 2 {
		t.Errorf("it found %v with %d searches, and the error %v", shown(found), w.vectors.Asked("QueryVectors"), err)
	}
}

// What is older than the windows gets one search, which can lose some. The reply says from when on that is, and a search that
// goes on from there finds it.
func TestAFilterThatIsTooBroad(t *testing.T) {
	for name, filter := range map[string]searchindex.Filter{
		"a sender": {From: []contract.Address{sam("sam")}}, "a time": {Since: late.AddDate(-10, 0, 0)},
	} {
		w := newWorld(t)
		old := w.fill("sam", late, 200, 1, 20)
		w.from("sam", "long", old.Add(-time.Minute), 0.3, 310)
		message, _ := w.store()
		w.from("sam", message, old.AddDate(0, 0, -2), 1, 1)
		words, wordsThread := w.store()
		w.index(words, roof, roof, 0) // at threadstest.At
		found, _, err := w.runWith(roof, filter)
		if err != nil || found.BackTo.IsZero() || !found.BackTo.After(old) || slices.ContainsFunc(found.Threads, func(t Thread) bool { return slices.Contains(t.Messages, message) }) {
			t.Fatalf("%s: it found %v back to %s, with the error %v", name, shown(found), found.BackTo, err)
		}
		if name == "a time" && (len(found.Threads) != 1 || found.Threads[0].ID != wordsThread || !found.Threads[0].Words) {
			t.Errorf("by words it found %v", shown(found))
		}
		filter.Before = found.BackTo
		found, _, err = w.runWith(roof, filter)
		if err != nil || len(found.Threads) != 1 || !found.BackTo.IsZero() || found.Threads[0].Messages[0] != message {
			t.Errorf("%s: going on, it found %v back to %s, with the error %v", name, shown(found), found.BackTo, err)
		}
	}
}

// A lookup is still one search, with the filter.
func TestALookupWithAFilter(t *testing.T) {
	w := newWorld(t)
	w.fill("sam", late, 10, 1, 20)
	message, thread := w.store()
	w.from("sam", message, late, 1, 1)
	other, _ := w.store()
	w.from("kim", other, late, 1, 1)
	found, _, err := w.runWith(`"tiles"`, searchindex.Filter{From: []contract.Address{sam("sam")}})
	if want := []string{thread + " WM " + message}; err != nil || !reflect.DeepEqual(shown(found), want) || w.vectors.Asked("QueryVectors") != 1 {
		t.Errorf("it found %v, with the error %v", shown(found), err)
	}
}

func TestAFilterWithoutTheModel(t *testing.T) {
	w := newWorld(t)
	w.fill("sam", late, 210, 1, 20)
	w.titan.Refuse = func(string) string { return "ThrottlingException" }
	found, _, err := w.runWith("tiles", searchindex.Filter{From: []contract.Address{sam("sam")}})
	if err != nil || found.ByMeaning || !found.BackTo.IsZero() {
		t.Errorf("it says back to %s, by meaning: %v, with the error %v", found.BackTo, found.ByMeaning, err)
	}
}

// At most 15 searches by meaning are under way at once, beside the one by words, and there aren't many more than the windows
// that 3,000 vectors need.
func TestHowManySearches(t *testing.T) {
	w := newWorld(t)
	w.fill("sam", late, 320, 1, 10)
	if _, _, err := w.runWith(roof, searchindex.Filter{Before: late}); err != nil {
		t.Fatal(err)
	}
	if asked := w.vectors.Asked("QueryVectors"); asked < 31 || asked > 62 {
		t.Errorf("there are %d searches", asked)
	}
}

func TestBrokenCounts(t *testing.T) {
	for name, row := range map[string]rows.Item{
		"no number": {rows.PK: rows.Text("A#a1#VEC"), rows.SK: rows.Text("2026-12-30")},
		"no day":    {rows.PK: rows.Text("A#a1#VEC"), rows.SK: rows.Text("2026-12"), "vectors": rows.Number(1)},
	} {
		w := newWorld(t)
		w.Put(row)
		if _, _, err := w.runWith(roof, searchindex.Filter{Before: late.AddDate(1, 0, 0)}); err == nil || strings.Contains(err.Error(), "2026") {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
}
