package search

import (
	"context"
	"time"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/byaddress"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
)

// maxPages is how many pages of up to 50 messages are read for one list, or one search. Many messages can be in one
// thread, or in trash or spam.
const maxPages = 20

// atATime is how many messages are taken before their threads are looked at.
const atATime = 100

// list gives the threads that are as wanted, with messages from the filter's senders, those with the newest such message first. It has no message
// from before its BackTo, so that whoever goes on from there misses none.
func (s Search) list(ctx context.Context, filter searchindex.Filter, wanted Wanted) (Found, error) {
	from := s.newest(filter)
	var listed []byaddress.Message
	threads := map[string]lists.Thread{} // with no ID if it isn't shown
	has := map[string]bool{}             // those that are in the list
	for more := true; more; {
		messages, err := from.take(ctx, atATime)
		if err != nil {
			return Found{}, err
		}
		more = len(messages) == atATime
		if err := s.look(ctx, messages, wanted, threads); err != nil {
			return Found{}, err
		}
		for _, m := range messages {
			if threads[m.Thread].ID == "" {
				continue
			}
			if !has[m.Thread] && len(has) == maxThreads {
				from.stop(m.At)
				more = false
				break
			}
			has[m.Thread] = true
			listed = append(listed, m)
		}
	}
	found := Found{BackTo: from.backTo}
	at := map[string]int{}
	for _, m := range listed {
		if m.At.Before(found.BackTo) {
			break
		}
		i, had := at[m.Thread]
		if !had {
			i = len(found.Threads)
			at[m.Thread], found.Threads = i, append(found.Threads, Thread{Thread: threads[m.Thread]})
		}
		if t := &found.Threads[i]; len(t.Messages) < maxShown {
			t.Messages = append(t.Messages, m.ID)
		}
	}
	return found, nil
}

// look adds the threads of some messages to those that are known.
func (s Search) look(ctx context.Context, messages []byaddress.Message, wanted Wanted, threads map[string]lists.Thread) error {
	var ids []string
	for _, m := range messages {
		if _, known := threads[m.Thread]; !known {
			ids = append(ids, m.Thread)
			threads[m.Thread] = lists.Thread{}
		}
	}
	shown, err := s.shown(ctx, ids, wanted)
	for id, thread := range shown {
		threads[id] = thread
	}
	return err
}

// sender is how far the messages of one sender are read.
type sender struct {
	address contract.Address
	read    bool                // its first page was read
	page    []byaddress.Message // those not taken yet
	more    bool                // there may be others, on the page that next is for
	next    string
	nextAt  time.Time // which are of this time or before, if it isn't zero
}

// newest reads the messages of some senders, the newest of them all first.
type newest struct {
	search  Search
	filter  searchindex.Filter
	senders []*sender
	had     map[string]bool // messages that were taken, as one can be from two senders
	pages   int
	backTo  time.Time // zero unless it stopped early
}

func (s Search) newest(filter searchindex.Filter) *newest {
	n := &newest{search: s, filter: filter, had: map[string]bool{}}
	for _, address := range filter.From {
		one := &sender{address: address, more: true}
		if !filter.Before.IsZero() {
			one.next, one.nextAt = byaddress.Before(filter.Before), filter.Before
		}
		n.senders = append(n.senders, one)
	}
	return n
}

// take gives the next messages, and fewer than asked for only if there are no more, or it has read enough.
func (n *newest) take(ctx context.Context, count int) ([]byaddress.Message, error) {
	var taken []byaddress.Message
	for len(taken) < count {
		var first *sender
		var unread time.Time // nobody knows which messages there are of this time or before
		for _, one := range n.senders {
			full, err := n.fill(ctx, one)
			if err != nil {
				return taken, err
			}
			if !full && one.nextAt.After(unread) {
				unread = one.nextAt
			}
			if len(one.page) > 0 && (first == nil || one.page[0].At.After(first.page[0].At)) {
				first = one
			}
		}
		if !unread.IsZero() && (first == nil || !first.page[0].At.After(unread)) { // another sender's newer ones still come
			n.stop(unread)
			break
		}
		if first == nil || first.page[0].At.Before(n.filter.Since) {
			break
		}
		m := first.page[0]
		first.page = first.page[1:]
		if !n.had[m.ID] {
			n.had[m.ID] = true
			taken = append(taken, m)
		}
	}
	return taken, nil
}

// fill makes sure that the sender's next message is there, if there is one. It is false if that would take too much reading.
func (n *newest) fill(ctx context.Context, one *sender) (bool, error) {
	for len(one.page) == 0 && one.more && (one.nextAt.IsZero() || !one.nextAt.Before(n.filter.Since)) {
		if one.read && n.pages >= maxPages-n.unread() {
			return false, nil
		}
		n.pages++
		one.read = true
		page, err := byaddress.Read(ctx, n.search.Rows, n.search.Table, n.search.Account, one.address, true, one.next)
		if err != nil {
			return false, err
		}
		one.page, one.more, one.next, one.nextAt = page.Messages, page.More, page.Next, page.NextAt
	}
	return true, nil
}

// unread is how many senders have had no page read. Each still gets one, or nobody knows how new its messages are. There are
// fewer senders than pages.
func (n *newest) unread() (count int) {
	for _, one := range n.senders {
		if !one.read {
			count++
		}
	}
	return count
}

// stop says that not all messages of this time were taken, but all newer ones were. What is complete starts with a whole
// second, as a filter has only those: the one after, unless that is where this search started. Then the rest of a second is
// missed, as whoever went on from there would get no further.
func (n *newest) stop(at time.Time) {
	n.backTo = at.Truncate(time.Second).Add(time.Second)
	if !n.filter.Before.IsZero() && !n.backTo.Before(n.filter.Before) {
		n.backTo = n.backTo.Add(-time.Second)
	}
}
