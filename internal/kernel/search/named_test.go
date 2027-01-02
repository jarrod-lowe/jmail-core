package search

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
)

// change changes a thread as core does, with its rows in lists.
func (w *world) change(thread string, change func(rows.Item) rows.Item) {
	w.t.Helper()
	err := commit.New(w.search.Rows, threadstest.Table, "a1", commit.Nobody).Do(w.t.Context(), func(ctx context.Context, tx *commit.Tx) error {
		key := rows.ThreadKey("a1", thread)
		before, err := tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
		if err != nil {
			return err
		}
		after := change(maps.Clone(before))
		tx.Put(after)
		tx.Log(rows.Item{})
		return lists.Update(tx, "a1", thread, before, after)
	})
	if err != nil {
		w.t.Fatal(err)
	}
}

// be puts a thread in a place and puts labels on it.
func (w *world) be(thread, place string, on ...string) {
	w.t.Helper()
	w.change(thread, func(row rows.Item) rows.Item {
		row = lists.Move(row, place, lists.ByYou, 1)
		for _, label := range on {
			row = lists.PutOn(row, label, lists.ByYou, 1)
		}
		return row
	})
}

func (w *world) see(thread string) {
	w.t.Helper()
	w.change(thread, func(row rows.Item) rows.Item {
		row["seen"] = &types.AttributeValueMemberBOOL{Value: true}
		return row
	})
}

func (w *world) runWanted(text string, filter searchindex.Filter, wanted Wanted) Found {
	w.t.Helper()
	found, log, err := w.runAll(text, filter, wanted)
	if err != nil || log != "" {
		w.t.Fatalf("the error is %v, and it logged %s", err, log)
	}
	return found
}

// By text, by a lookup, by sender, and with too many messages to name them, what is found is in threads that are as wanted.
func TestWanted(t *testing.T) {
	w := newWorld(t)
	names := map[string]string{} // of each thread
	store := func(name string, minute int) string {
		stored := w.storeFrom(late.Add(time.Duration(minute)*time.Minute), "sam")
		w.from("sam", stored.MessageID, late.Add(time.Duration(minute)*time.Minute), 0.5, 1)
		names[stored.ThreadID] = name
		return stored.ThreadID
	}
	store("inbox", 1)
	w.be(store("desk", 2), "desk", "lb_1")
	w.be(store("archive", 3), "archive", "lb_1", "lb_2", labels.Flagged)
	done := store("done", 4)
	w.be(done, "archive", "lb_2")
	w.see(done)
	w.be(store("trash", 5), labels.Trash, "lb_1")
	w.be(store("spam", 6), labels.Spam, labels.Flagged)
	minute := func(n int) time.Time { return late.Add(time.Duration(n) * time.Minute) }

	for name, c := range map[string]struct {
		wanted        Wanted
		since, before time.Time
		want          string
	}{
		"anything":             {want: "archive desk done inbox"},
		"a place":              {wanted: Wanted{Places: []string{"desk"}}, want: "desk"},
		"two places":           {wanted: Wanted{Places: []string{"desk", "archive"}}, want: "archive desk done"},
		"trash":                {wanted: Wanted{Places: []string{"trash"}}, want: "trash"},
		"trash and another":    {wanted: Wanted{Places: []string{"desk", "trash"}, Labels: []string{"lb_1"}}, want: "desk trash"},
		"flagged spam":         {wanted: Wanted{Places: []string{"spam"}, Labels: []string{"flagged"}}, want: "spam"},
		"a label":              {wanted: Wanted{Labels: []string{"lb_1"}}, want: "archive desk"},
		"two labels":           {wanted: Wanted{Labels: []string{"lb_1", "lb_2"}}, want: "archive"},
		"unseen":               {wanted: Wanted{Unseen: true}, want: "archive desk inbox"},
		"all kinds":            {wanted: Wanted{Places: []string{"archive"}, Labels: []string{"lb_2", "flagged"}, Unseen: true}, want: "archive"},
		"nothing":              {wanted: Wanted{Places: []string{"think"}}},
		"a label in no thread": {wanted: Wanted{Places: []string{"desk"}, Labels: []string{"lb_2"}}},
		"since":                {wanted: Wanted{Unseen: true}, since: minute(2), want: "archive desk"},
		"before":               {wanted: Wanted{Unseen: true}, before: minute(2), want: "inbox"},
		"a time":               {wanted: Wanted{Unseen: true}, since: minute(2), before: minute(3), want: "desk"},
	} {
		all := func(found Found) string {
			var got []string
			for _, t := range found.Threads {
				got = append(got, names[t.ID])
			}
			slices.Sort(got)
			return strings.Join(got, " ")
		}
		filter := searchindex.Filter{Since: c.since, Before: c.before}
		sender := senders("sam")
		sender.Since, sender.Before = c.since, c.before
		for way, found := range map[string]Found{
			"text": w.runWanted("made tiles", filter, c.wanted), "lookup": w.runWanted(`"tiles"`, filter, c.wanted),
			"text and sender": w.runWanted("made tiles", sender, c.wanted), "sender": w.runWanted("", sender, c.wanted),
		} {
			if got := all(found); got != c.want || found.Incomplete || !found.BackTo.IsZero() || found.ByMeaning != (way != "sender") {
				t.Errorf("%s, by %s: it found %q, not %q: %+v", name, way, got, c.want, found)
			}
		}
		found, err := w.search.find(t.Context(), "made tiles", filter, c.wanted, deep)
		if got := all(found); err != nil || got != c.want {
			t.Errorf("%s, dropped afterwards: it found %q, not %q, with the error %v", name, got, c.want, err)
		}
	}
}

// With no message that could be found, it costs nothing.
func TestNoMessagesToName(t *testing.T) {
	w := newWorld(t)
	message, _ := w.store()
	w.index(message, roof, roof, 1)
	for _, text := range []string{roof, `"roof"`} {
		if found := w.runWanted(text, searchindex.Filter{}, Wanted{Labels: []string{"lb_1"}}); len(found.Threads) != 0 || !found.ByMeaning || found.Incomplete {
			t.Errorf("it found %+v", found)
		}
	}
	if w.vectors.Asked("QueryVectors") != 0 || len(w.titan.Texts()) != 0 {
		t.Error("it searches")
	}
}

// What changes while the search runs is as it is at the end.
func TestAThreadThatMovesDuringASearch(t *testing.T) {
	w := newWorld(t)
	message, thread := w.store()
	w.index(message, roof, roof, 1)
	var once sync.Once
	w.vectors.Refuse = func(r vectortest.Request) string {
		if r.Operation == "QueryVectors" {
			once.Do(func() { w.be(thread, "archive") })
		}
		return ""
	}
	if found := w.runWanted(roof, searchindex.Filter{}, Wanted{Places: []string{"inbox"}}); len(found.Threads) != 0 {
		t.Errorf("it found %v", shown(found))
	}
}

// longThread is a thread with a label and so many messages, one a minute back from late, whose row says that it has as many. It
// gives their IDs.
func (w *world) longThread(label string, messages int) (thread string, ids []string) {
	w.t.Helper()
	first := w.storeFrom(late, "sam")
	w.change(first.ThreadID, func(row rows.Item) rows.Item {
		row["count"] = rows.Number(int64(messages))
		row["first"] = rows.Text(rows.Position(late.Add(-time.Duration(messages-1)*time.Minute), first.MessageID))
		return lists.PutOn(row, label, lists.ByYou, 1)
	})
	ids = append(ids, first.MessageID)
	var some []rows.Item
	for i := range messages - 1 {
		id := threadstest.ID(i)
		some = append(some, rows.MessageInThread("a1", first.ThreadID, id, late.Add(-time.Duration(i+1)*time.Minute)))
		row := rows.MessageKey("a1", id)
		row["thread"] = rows.Text(first.ThreadID)
		some, ids = append(some, row), append(ids, id)
	}
	if err := rows.PutAll(w.t.Context(), w.search.Rows, threadstest.Table, some); err != nil {
		w.t.Fatal(err)
	}
	return first.ThreadID, ids
}

func (w *world) queries() (all []map[string]any) {
	for _, r := range w.vectors.Requests() {
		if r.Operation == "QueryVectors" {
			all = append(all, r.Body)
		}
	}
	return all
}

// messagesIn gives those that a query names.
func messagesIn(body map[string]any) (ids []string) {
	filter, _ := body["filter"].(map[string]any)
	parts, _ := filter["$and"].([]any)
	for _, part := range parts {
		if of, ok := part.(map[string]any)["msg"].(map[string]any); ok {
			for _, id := range of["$in"].([]any) {
				ids = append(ids, fmt.Sprint(id))
			}
		}
	}
	return ids
}

// 500 messages are all named, 50 in each search. One more, and they are looked for among all others.
func TestManyMessagesToName(t *testing.T) {
	w := newWorld(t)
	thread, ids := w.longThread("lb_1", 501)
	w.index(ids[499], "a roof", roof, 1)
	w.index(ids[250], "the quote for a roof", roof, 0.3) // in another group, with more of the words
	other, _ := w.store()
	w.index(other, roof, roof, 1)
	wanted := Wanted{Labels: []string{"lb_1"}}
	most := searchindex.Filter{Since: late.Add(-499 * time.Minute)} // all but one
	want := []string{thread + " WM " + ids[499] + "," + ids[250]}

	found := w.runWanted(roof, most, wanted)
	if !reflect.DeepEqual(shown(found), want) || found.Incomplete {
		t.Errorf("it found %v: %+v", shown(found), found)
	}
	asked := w.queries()
	if len(asked) != 20 {
		t.Errorf("there are %d searches, and not 10 of each kind", len(asked))
	}
	named := map[string]int{}
	for _, body := range asked {
		list := messagesIn(body)
		if len(list) != 50 {
			t.Errorf("a search names %d messages", len(list))
		}
		for _, id := range list {
			named[id]++
		}
	}
	if len(named) != 500 || named[ids[0]] != 2 {
		t.Errorf("they name %d messages", len(named))
	}

	// A lookup has those with the words first, the best of them before the others.
	found = w.runWanted(`"the quote for a roof"`, most, wanted)
	if want := []string{thread + " WM " + ids[250] + "," + ids[499]}; !reflect.DeepEqual(shown(found), want) || found.Incomplete {
		t.Errorf("a lookup found %v: %+v", shown(found), found)
	}

	// Whether the thread's count says so, or only its messages do.
	for _, filter := range []searchindex.Filter{{}, {Since: late.Add(-500*time.Minute + time.Second - time.Minute)}} {
		before := len(w.queries())
		found = w.runWanted(roof, filter, wanted)
		if !reflect.DeepEqual(shown(found), want) || !found.Incomplete || !found.BackTo.IsZero() {
			t.Errorf("with one more it found %v: %+v", shown(found), found)
		}
		if n := len(w.queries()) - before; n != 2 {
			t.Errorf("there are %d searches, not 2", n)
		}
	}
	w.change(thread, func(row rows.Item) rows.Item { delete(row, "first"); return row })
	if found = w.runWanted(roof, searchindex.Filter{}, wanted); !found.Incomplete || len(found.Threads) != 1 {
		t.Errorf("without the time of its first message it found %v: %+v", shown(found), found)
	}
}

// Messages with many vectors are in more groups, so that none hides another. With too many vectors, not all are searched.
func TestLongMessagesToName(t *testing.T) {
	w := newWorld(t)
	thread, ids := w.longThread("lb_1", 50)
	vectors := func(id string, n int64) {
		t.Helper()
		key := rows.MessageKey("a1", id)
		row := maps.Clone(key)
		row["thread"], row["vectors"] = rows.Text(thread), rows.Number(n)
		if err := rows.PutAll(t.Context(), w.search.Rows, threadstest.Table, []rows.Item{row}); err != nil {
			t.Fatal(err)
		}
	}
	near := slices.Repeat([]float64{0.2}, 7)
	for i, id := range ids {
		if i == 30 {
			w.index(id, "tiles", roof, 0.2, 0.2, 0.2, 1, 0.2, 0.2, 0.2) // the nearest, and the first that AWS would leave out
		} else {
			w.index(id, "tiles", roof, near...)
		}
		vectors(id, 7)
	}
	wanted := Wanted{Labels: []string{"lb_1"}}
	found := w.runWanted(roof, searchindex.Filter{}, wanted)
	if got := shown(found); len(got) != 1 || !strings.HasPrefix(got[0], thread+" M "+ids[30]+",") || found.Incomplete {
		t.Errorf("it found %v: %+v", got, found)
	}
	if n := len(w.queries()); n != 1+4 { // 14 messages have 98 vectors
		t.Errorf("there are %d searches", n)
	}

	vectors(ids[0], inWindows-49*7)
	if found := w.runWanted(roof, searchindex.Filter{}, wanted); found.Incomplete {
		t.Error("it is incomplete with as many vectors as it can search")
	}
	vectors(ids[0], inWindows-49*7+1)
	if found := w.runWanted(roof, searchindex.Filter{}, wanted); !found.Incomplete {
		t.Error("it isn't incomplete with too many vectors")
	}
}

// Of a thread with up to two messages, its own row names them, so nothing else is read.
func TestFew(t *testing.T) {
	first, last := late.Add(-time.Hour), late
	two := lists.Thread{First: "a", FirstAt: first, Last: "b", LastAt: last, Count: 2}
	one := lists.Thread{First: "a", FirstAt: last, Last: "a", LastAt: last, Count: 1}
	for name, c := range map[string]struct {
		thread        lists.Thread
		since, before time.Time
		want          string
		known         bool
	}{
		"one":               {thread: one, want: "a", known: true},
		"one, since then":   {thread: one, since: last, want: "a", known: true},
		"one, before then":  {thread: one, before: last, known: true},
		"two":               {thread: two, want: "b a", known: true},
		"two, since":        {thread: two, since: first.Add(time.Second), want: "b", known: true},
		"two, before":       {thread: two, before: last, want: "a", known: true},
		"two, neither":      {thread: two, since: first.Add(time.Second), before: last, known: true},
		"three":             {thread: lists.Thread{First: "a", Last: "b", Count: 3}},
		"none":              {thread: lists.Thread{First: "a", Last: "a"}},
		"no first":          {thread: lists.Thread{Last: "a", Count: 1}},
		"no last":           {thread: lists.Thread{First: "a", Count: 1}},
		"one, but two IDs":  {thread: lists.Thread{First: "a", Last: "b", Count: 1}},
		"two, but the same": {thread: lists.Thread{First: "a", Last: "a", Count: 2}},
	} {
		got, known := few(c.thread, searchindex.Filter{Since: c.since, Before: c.before})
		if strings.Join(got, " ") != c.want || known != c.known {
			t.Errorf("%s: it has %v, and it is known: %v", name, got, known)
		}
	}
}

// crowd puts more threads in a list than are looked at, if it has one already. There is nothing else of them.
func (w *world) crowd(list string) {
	w.t.Helper()
	var some []rows.Item
	for i := range maxListed {
		some = append(some, rows.ThreadInList("a1", list, threadstest.ID(i), late))
	}
	if err := rows.PutAll(w.t.Context(), w.search.Rows, threadstest.Table, some); err != nil {
		w.t.Fatal(err)
	}
}

// With very many threads in a list, another that is short will do, and then none is left out.
func TestTheShortestList(t *testing.T) {
	w := newWorld(t)
	message, thread := w.store()
	w.be(thread, "inbox", "lb_1")
	w.index(message, roof, roof, 1)
	w.crowd("inbox")
	for name, c := range map[string]struct {
		wanted     Wanted
		incomplete bool
	}{
		"the long list": {Wanted{Places: []string{"inbox"}}, true},
		"another too":   {Wanted{Places: []string{"inbox"}, Labels: []string{"lb_1"}}, false},
		"with a place whose threads are in no other": {Wanted{Places: []string{"inbox", "trash"}, Labels: []string{"lb_1"}}, true},
	} {
		if found := w.runWanted(roof, searchindex.Filter{}, c.wanted); len(found.Threads) != 1 || found.Incomplete != c.incomplete {
			t.Errorf("%s: it found %v: %+v", name, shown(found), found)
		}
	}
}

func TestNamedWithoutTheModel(t *testing.T) {
	w := newWorld(t)
	thread, ids := w.longThread("lb_1", 60)
	w.index(ids[55], "a roof", roof, 0)
	w.index(ids[1], "tiles", roof, 1)
	w.titan.Refuse = func(string) string { return "ThrottlingException" }
	for _, text := range []string{roof, `"roof"`} {
		found, log, err := w.runAll(text, searchindex.Filter{}, Wanted{Labels: []string{"lb_1"}})
		if want := []string{thread + " W " + ids[55]}; err != nil || found.ByMeaning || !reflect.DeepEqual(shown(found), want) || !strings.Contains(log, "by words alone") {
			t.Errorf("it found %v, with the error %v", shown(found), err)
		}
	}
}

func TestNamedThatFails(t *testing.T) {
	for name, fail := range map[string]func(*world, string){
		"the index": func(w *world, _ string) {
			w.vectors.Refuse = func(vectortest.Request) string { return "AccessDeniedException" }
		},
		"only by meaning": func(w *world, _ string) {
			w.vectors.Refuse = func(r vectortest.Request) string {
				if r.Body["queryVector"] != nil {
					return "AccessDeniedException"
				}
				return ""
			}
		},
		"a broken thread": func(w *world, thread string) { w.Put(rows.ThreadKey("a1", thread)) },
	} {
		w := newWorld(t)
		thread, ids := w.longThread("lb_1", 60)
		w.index(ids[1], "roof", roof, 1)
		fail(w, thread)
		if found, _, err := w.runAll(roof, searchindex.Filter{}, Wanted{Labels: []string{"lb_1"}}); err == nil {
			t.Errorf("%s: there is no error, and it found %v", name, shown(found))
		}
	}
}

// With too many messages in threads that fit, those of the sender are named instead, if they aren't too many.
func TestASenderAmongTooManyMessages(t *testing.T) {
	w := newWorld(t)
	crowded, _ := w.longThread("lb_1", 501) // in the inbox and unseen, and it fits all that is asked for here
	w.be(crowded, "inbox", "lb_2")
	minute := func(n int) time.Time { return late.Add(time.Duration(n) * time.Minute) }
	names := map[string]string{} // of each message
	store := func(name string, at int, from ...string) string {
		stored := w.storeFrom(minute(at), from...)
		w.from(from[0], stored.MessageID, minute(at), 0.5, 1)
		names[stored.MessageID] = name
		return stored.ThreadID
	}
	store("old", -600, "kim")
	w.be(store("both", 1, "kim", "lee"), "inbox", "lb_1", "lb_2")
	w.be(store("desk", 2, "kim"), "desk", "lb_1")
	w.see(store("seen", 3, "kim"))
	w.be(store("trash", 4, "kim"), labels.Trash, "lb_1")
	w.be(store("spam", 5, "kim"), labels.Spam, "lb_1")
	store("new", 6, "kim")
	store("lee's", 7, "lee")
	store("another's", 8, "ann")

	inbox := Wanted{Places: []string{"inbox"}}
	kim, two := senders("kim"), senders("kim", "lee")
	since, before := kim, kim
	since.Since, before.Before = minute(-599), minute(6)
	for name, c := range map[string]struct {
		filter searchindex.Filter
		wanted Wanted
		want   string
	}{
		"a place":             {kim, inbox, "both new old seen"},
		"two senders":         {two, inbox, "both lee's new old seen"},
		"trash and another":   {kim, Wanted{Places: []string{"inbox", "trash"}}, "both new old seen trash"},
		"a label":             {kim, Wanted{Labels: []string{"lb_1"}}, "both desk"},
		"two labels":          {kim, Wanted{Labels: []string{"lb_1", "lb_2"}}, "both"},
		"unseen":              {kim, Wanted{Unseen: true}, "both desk new old"},
		"a place, and unseen": {kim, Wanted{Places: []string{"inbox"}, Unseen: true}, "both new old"},
		"since":               {since, inbox, "both new seen"},
		"before":              {before, inbox, "both old seen"},
		"a sender of nothing": {senders("nobody"), inbox, ""},
	} {
		for _, text := range []string{"made tiles", `"tiles"`} {
			had := len(w.queries())
			found := w.runWanted(text, c.filter, c.wanted)
			var got []string
			for _, thread := range found.Threads {
				for _, id := range thread.Messages {
					got = append(got, names[id])
				}
			}
			slices.Sort(got)
			if strings.Join(got, " ") != c.want || found.Incomplete || !found.BackTo.IsZero() || !found.ByMeaning {
				t.Errorf("%s, by %s: it found %q, not %q: %+v", name, text, got, c.want, found)
			}
			for _, body := range w.queries()[had:] {
				if ids := messagesIn(body); len(ids) == 0 || len(slices.Compact(slices.Sorted(slices.Values(ids)))) != len(ids) {
					t.Errorf("%s, by %s: a search names %v", name, text, ids)
				}
			}
		}
	}
	if found := w.runWanted("made tiles", searchindex.Filter{}, inbox); !found.Incomplete {
		t.Error("with no sender it isn't incomplete")
	}
}

// Of a sender with many messages, only those in threads that fit count, up to 500 of them.
func TestASenderWithManyMessages(t *testing.T) {
	w := newWorld(t)
	w.storeFrom(late, "ann") // so that the inbox has one thread more than it puts there
	w.crowd("inbox")
	fits, trash := threadstest.ID(5000), threadstest.ID(5001)
	// 990 messages, a second apart: 501 that fit, and the others older, but for the last, which fits too.
	ids := w.copies(w.storeFrom(late.Add(-time.Hour), "kim"), late, 990, func(i int) string {
		if i < 501 || i == 989 {
			return fits
		}
		return trash
	})
	w.move(trash, labels.Trash)
	at := func(i int) time.Time { return late.Add(-time.Duration(i+1) * time.Second) }
	w.from("sam", ids[989], at(989), 1, 1)
	w.from("sam", ids[500], at(500), 0.5, 1)
	inbox := Wanted{Places: []string{"inbox"}}
	for name, c := range map[string]struct {
		since, before int // the last and the first that are in the time
		want          string
		incomplete    bool
	}{
		"few that fit":             {989, 499, ids[989] + "," + ids[500], false},
		"500 that fit":             {989, 2, ids[989] + "," + ids[500], false},
		"501 that fit":             {989, 1, ids[989] + "," + ids[500], true},
		"500 of them, and no more": {500, 1, ids[500], false},
	} {
		filter := senders("sam")
		filter.Since, filter.Before = at(c.since), at(c.before-1)
		found := w.runWanted(roof, filter, inbox)
		if want := []string{fits + " M " + c.want}; !reflect.DeepEqual(shown(found), want) || found.Incomplete != c.incomplete || !found.BackTo.IsZero() {
			t.Errorf("%s: it found %v, not %v: %+v", name, shown(found), want, found)
		}
	}
}

// Of a sender with very many messages, not all are read, so some that fit may be missed, however few do.
func TestASenderWithTooManyToRead(t *testing.T) {
	w := newWorld(t)
	w.storeFrom(late, "ann")
	w.crowd("inbox")
	fits, trash := threadstest.ID(5000), threadstest.ID(5001)
	ids := w.copies(w.storeFrom(late.Add(-time.Hour), "kim"), late, 1030, func(i int) string {
		if i == 0 {
			return fits
		}
		return trash
	})
	w.move(trash, labels.Trash)
	w.from("sam", ids[0], late.Add(-time.Second), 1, 1)
	for name, c := range map[string]struct {
		since      time.Time
		incomplete bool
	}{
		"just all read": {late.Add(-999 * time.Second), false},
		"more":          {time.Time{}, true},
	} {
		filter := senders("sam")
		filter.Since = c.since
		found := w.runWanted(roof, filter, Wanted{Places: []string{"inbox"}})
		if want := []string{fits + " M " + ids[0]}; !reflect.DeepEqual(shown(found), want) || found.Incomplete != c.incomplete || !found.BackTo.IsZero() {
			t.Errorf("%s: it found %v, not %v: %+v", name, shown(found), want, found)
		}
	}
}

// The vectors that the address rows count are as many as can be searched, or too many. A message with none counts as one.
func TestASenderWithLongMessages(t *testing.T) {
	w := newWorld(t)
	w.storeFrom(late, "ann")
	w.crowd("inbox")
	fits := threadstest.ID(5000)
	ids := w.copies(w.storeFrom(late.Add(-time.Hour), "kim"), late, 3, func(int) string { return fits })
	w.from("sam", ids[2], late.Add(-3*time.Second), 1, 1)
	w.count("sam", ids[0], late.Add(-time.Second), 0)
	for vectors, incomplete := range map[int]bool{inWindows - 2: false, inWindows - 1: true} {
		w.count("sam", ids[1], late.Add(-2*time.Second), vectors)
		found := w.runWanted(roof, senders("sam"), Wanted{Places: []string{"inbox"}})
		if want := []string{fits + " M " + ids[2]}; !reflect.DeepEqual(shown(found), want) || found.Incomplete != incomplete {
			t.Errorf("with %d vectors it found %v, not %v: %+v", vectors, shown(found), want, found)
		}
	}
}

// Mail from before there were address rows is still found if the place has few messages, so the place comes first.
func TestASenderWithNoAddressRows(t *testing.T) {
	w := newWorld(t)
	stored := w.storeFrom(late, "kim")
	w.from("sam", stored.MessageID, late, 1, 1) // the index says that it is from sam, and no address row of the message does
	inbox := Wanted{Places: []string{"inbox"}}
	if found := w.runWanted(roof, senders("sam"), inbox); len(found.Threads) != 1 || found.Incomplete {
		t.Errorf("it found %v: %+v", shown(found), found)
	}
}

func TestASenderThatFails(t *testing.T) {
	for name, fail := range map[string]func(*world, string){
		"an address row": func(w *world, _ string) {
			w.Put(rows.Item{rows.PK: rows.Text(rows.AddressPartition("a1", "madeup", sam("sam").Value)), rows.SK: rows.Text("0")})
		},
		"a broken thread": func(w *world, thread string) { w.Put(rows.ThreadKey("a1", thread)) },
	} {
		w := newWorld(t)
		thread := w.storeFrom(late, "sam").ThreadID
		w.crowd("inbox")
		fail(w, thread)
		if _, all, err := w.search.ofSenders(t.Context(), senders("sam"), Wanted{Places: []string{"inbox"}}); err == nil || all {
			t.Errorf("%s: there is no error, or it has all", name)
		}
		if _, _, err := w.runAll(roof, senders("sam"), Wanted{Places: []string{"inbox"}}); err == nil {
			t.Errorf("%s: a search has no error", name)
		}
	}
}
