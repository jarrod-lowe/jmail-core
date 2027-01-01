package search

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/byaddress"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// storeFrom stores a message from these senders, at this time.
func (w *world) storeFrom(at time.Time, names ...string) intake.Committed {
	w.t.Helper()
	return w.Store(contract.Content{}, func(e *contract.Envelope, _ *[]intake.File) {
		e.SortAt = at
		for _, name := range names {
			e.Participants = append(e.Participants, contract.Participant{Role: contract.RoleFrom, Address: sam(name)})
		}
		e.Participants = append(e.Participants, contract.Participant{Role: contract.RoleTo, Address: sam("me")})
	})
}

func senders(names ...string) (filter searchindex.Filter) {
	for _, name := range names {
		filter.From = append(filter.From, sam(name))
	}
	return filter
}

func TestListingBySender(t *testing.T) {
	w := newWorld(t)
	minute := func(n int) time.Time { return late.Add(time.Duration(n)*time.Minute + 500*time.Millisecond) }
	one, two := w.storeFrom(minute(1), "sam"), w.storeFrom(minute(2), "kim")
	three, four := w.storeFrom(minute(3), "sam", "kim"), w.storeFrom(minute(4), "sam")
	trash, spam := w.storeFrom(minute(5), "sam"), w.storeFrom(minute(6), "sam")
	w.move(trash.ThreadID, "trash")
	w.move(spam.ThreadID, "spam")
	w.Change(one.MessageID, func(row rows.Item) { row["thread"] = rows.Text(four.ThreadID) }) // as if it were in that thread
	w.Remove(rows.ThreadKey("a1", one.ThreadID))
	with := func(filter searchindex.Filter, since, before time.Time) searchindex.Filter {
		filter.Since, filter.Before = since, before
		return filter
	}
	second := func(n int) time.Time { return minute(n).Truncate(time.Second) }
	show := func(c intake.Committed, more ...intake.Committed) string {
		all := c.ThreadID + "  " + c.MessageID
		for _, m := range more {
			all += "," + m.MessageID
		}
		return all
	}
	for name, c := range map[string]struct {
		filter searchindex.Filter
		want   []string
	}{
		"one":       {senders("sam"), []string{show(four, one), show(three)}},
		"two":       {senders("sam", "kim"), []string{show(four, one), show(three), show(two)}},
		"the other": {senders("kim"), []string{show(three), show(two)}},
		"to":        {senders("me"), nil},
		"nobody":    {senders("nobody"), nil},
		"since":     {with(senders("sam", "kim"), second(2), time.Time{}), []string{show(four), show(three), show(two)}},
		"before":    {with(senders("sam", "kim"), time.Time{}, second(4)), []string{show(three), show(two), four.ThreadID + "  " + one.MessageID}},
		"both":      {with(senders("sam", "kim"), second(3), second(4)), []string{show(three)}},
	} {
		found, log, err := w.runWith("", c.filter)
		if err != nil || log != "" || found.ByMeaning || !found.BackTo.IsZero() || !reflect.DeepEqual(shown(found), c.want) {
			t.Errorf("%s: it found %q, not %q, back to %s, with the error %v", name, shown(found), c.want, found.BackTo, err)
		}
	}
	if w.vectors.Asked("QueryVectors") != 0 || len(w.titan.Texts()) != 0 {
		t.Error("it searches the index")
	}
}

// copies puts many messages from sam in the table, one a second back from a time, each in the thread that this says. It gives
// their IDs, the newest first.
func (w *world) copies(first intake.Committed, until time.Time, count int, threadOf func(int) string) (ids []string) {
	w.t.Helper()
	read := func(key rows.Item) rows.Item {
		found, err := rows.ReadBatch(w.t.Context(), w.search.Rows, threadstest.Table, []rows.Item{key}, nil)
		if err != nil || len(found) != 1 {
			w.t.Fatal(err)
		}
		return found[0]
	}
	message, thread := read(rows.MessageKey("a1", first.MessageID)), read(rows.ThreadKey("a1", first.ThreadID))
	message["envelope"] = rows.Text(".envelope-aa")
	for i := range count {
		id := threadstest.ID(i)
		ids = append(ids, id)
		w.count("sam", id, until.Add(-time.Duration(i+1)*time.Second), 1)
		message[rows.PK], message["thread"] = rows.Text(rows.MessagePartition("a1", id)), rows.Text(threadOf(i))
		w.Put(message)
		thread[rows.PK] = rows.Text(rows.ThreadPartition("a1", threadOf(i)))
		w.Put(thread)
	}
	return ids
}

// goOn lists again and again, each time from where the one before ended, and gives the messages of each.
func (w *world) goOn(filter searchindex.Filter) (lists [][]string) {
	w.t.Helper()
	for {
		found, _, err := w.runWith("", filter)
		if err != nil || len(lists) == 20 {
			w.t.Fatalf("after %d lists, the error is %v", len(lists), err)
		}
		var ids []string
		for _, t := range found.Threads {
			ids = append(ids, t.Messages...)
		}
		lists = append(lists, ids)
		if found.BackTo.IsZero() {
			return lists
		}
		filter.Before = found.BackTo
	}
}

func TestALongListGoesOn(t *testing.T) {
	w := newWorld(t)
	ids := w.copies(w.storeFrom(late.Add(-time.Hour), "kim"), late, 120, threadstest.ID)
	lists := w.goOn(senders("sam"))
	if len(lists) != 3 || len(lists[0]) != 50 || len(lists[1]) != 50 || !slices.Equal(slices.Concat(lists...), ids) {
		t.Errorf("the lists have %d, and all of them %d", len(lists), len(slices.Concat(lists...)))
	}
	if found, _, err := w.runWith("", senders("sam", "nobody")); err != nil || len(found.Threads) != 50 || !found.BackTo.Equal(late.Add(-50*time.Second)) {
		t.Errorf("it gives %d back to %s, with the error %v", len(found.Threads), found.BackTo, err)
	}
}

// With very many messages in one thread, the list stops, and the next one goes on.
func TestAListReadsOnlySoMuch(t *testing.T) {
	w := newWorld(t)
	thread := threadstest.ID(5000)
	w.copies(w.storeFrom(late.Add(-time.Hour), "kim"), late, 1030, func(int) string { return thread })
	found, _, err := w.runWith("", senders("sam"))
	if err != nil || len(found.Threads) != 1 || len(found.Threads[0].Messages) != 10 || found.BackTo.IsZero() {
		t.Fatalf("it gives %v back to %s, with the error %v", shown(found), found.BackTo, err)
	}
	if lists := w.goOn(senders("sam")); len(lists) != 2 || len(lists[1]) != 10 {
		t.Errorf("there are %d lists", len(lists))
	}
}

// One sender can have no page left to read while another has newer messages waiting. Those still come, or whoever goes on from
// where the list stopped would never see them.
func TestAListThatStopsGivesAllThatIsNewer(t *testing.T) {
	ago := func(seconds int) time.Time { return late.Add(-time.Duration(seconds) * time.Second) }
	for name, c := range map[string]struct {
		since, back time.Time
		want        int
	}{
		"stopped":                  {time.Time{}, ago(99), 2},
		"nothing left in its time": {ago(60), time.Time{}, 2},
	} {
		n := &newest{
			filter: searchindex.Filter{Since: c.since}, had: map[string]bool{}, pages: maxPages,
			senders: []*sender{
				{read: true, more: true, next: "older", nextAt: ago(100)},
				{page: []byaddress.Message{{ID: "a", At: ago(10)}, {ID: "b", At: ago(50)}, {ID: "c", At: ago(200)}}},
			},
		}
		if got, err := n.take(t.Context(), 100); err != nil || len(got) != c.want || !n.backTo.Equal(c.back) {
			t.Errorf("%s: it gives %v back to %s, with the error %v", name, got, n.backTo, err)
		}
	}
}

// Pages that turn out to be empty can use up what may be read. Every sender has its first page all the same, as nobody would
// know otherwise how new its messages are.
func TestAListReadsSomethingOfEachSender(t *testing.T) {
	w := newWorld(t)
	kims, cutoff := w.storeFrom(late, "kim"), late.Add(-time.Hour)
	n := w.search.newest(senders("sam", "kim"))
	n.pages = maxPages - 1
	sams := n.senders[0]
	sams.read, sams.next, sams.nextAt = true, byaddress.Before(cutoff), cutoff
	got, err := n.take(t.Context(), 100)
	if err != nil || len(got) != 1 || got[0].ID != kims.MessageID || !n.backTo.Equal(cutoff.Truncate(time.Second).Add(time.Second)) {
		t.Errorf("it gives %v back to %s, with the error %v", got, n.backTo, err)
	}
}

// Many messages can have times in one second. A list isn't given twice, so that whoever goes on gets to its end.
func TestAListOfOneSecond(t *testing.T) {
	w := newWorld(t)
	first := w.storeFrom(late, "sam")
	for i := range 54 {
		w.storeFrom(late.Add(time.Duration(i+1)*time.Millisecond), "sam")
	}
	w.storeFrom(late.Add(-time.Second), "sam")
	if lists := w.goOn(senders("sam")); len(lists) > 3 || len(lists[len(lists)-1]) == 0 || slices.Contains(lists[len(lists)-1], first.MessageID) {
		t.Errorf("the lists are %v", lists)
	}
}

func TestAListThatFails(t *testing.T) {
	w := newWorld(t)
	w.Put(rows.Item{rows.PK: rows.Text(rows.AddressPartition("a1", "madeup", sam("sam").Value)), rows.SK: rows.Text("0")})
	if found, _, err := w.runWith("", senders("sam")); err == nil {
		t.Errorf("there is no error, and it found %v", shown(found))
	}
	if _, _, err := w.runWith(roof, senders("sam")); err == nil {
		t.Error("with a text there is no error")
	}
}
