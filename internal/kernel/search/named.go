package search

import (
	"cmp"
	"context"
	"slices"
	"sync/atomic"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads"
	"golang.org/x/sync/errgroup"
)

// The index doesn't have a thread's place, its labels or whether it is unread. So a search that goes by those looks up the
// messages of such threads first, and names them. "Filters" in SEARCH-DESIGN.md says what it does if there are too many.
const (
	maxNamed  = 500  // messages
	maxListed = 1000 // threads, whose rows are read to see whether they are as wanted
	inGroup   = 50   // messages that one search names. AWS takes up to 100 conditions, and the senders and times are some too
)

// Wanted is what a thread has to be now for its messages to be found.
type Wanted struct {
	Places []string // it is in one of these, or with none in any but trash and spam
	Labels []string // it has all of these, which can be labels.Flagged too
	Unread bool     // it is unread. False is any
}

func (w Wanted) isEmpty() bool { return len(w.Places) == 0 && len(w.Labels) == 0 && !w.Unread }

func (w Wanted) has(thread lists.Thread) bool {
	switch {
	case thread.Place == "": // it is in no list
		return false
	case len(w.Places) == 0 && hidden(thread.Place), len(w.Places) > 0 && !slices.Contains(w.Places, thread.Place):
		return false
	}
	return (thread.Unread || !w.Unread) && !slices.ContainsFunc(w.Labels, func(id string) bool {
		return !slices.ContainsFunc(thread.Labels, func(l lists.Label) bool { return l.ID == id })
	})
}

// hidden says whether the threads in a place are in no list but that of the place.
func hidden(place string) bool { return place == labels.Trash || place == labels.Spam }

// lists are ways to find all threads that are as wanted: each is some lists that have them all between them, and others too.
func (w Wanted) lists() (ways [][]string) {
	if len(w.Places) > 0 {
		ways = append(ways, w.Places)
	}
	if slices.ContainsFunc(w.Places, hidden) {
		return ways
	}
	for _, label := range w.Labels {
		ways = append(ways, []string{label})
	}
	if w.Unread {
		ways = append(ways, []string{labels.Unread})
	}
	return ways
}

// named gives the IDs of all messages in threads that are as wanted, and in the time of the filter. All is false, and there are
// none, if there are too many of them, or too many threads to look at.
func (s Search) named(ctx context.Context, filter searchindex.Filter, wanted Wanted) (ids []string, all bool, err error) {
	candidates, all, err := s.fewest(ctx, filter.Since, wanted.lists())
	if err != nil || !all {
		return nil, false, err
	}
	shown, err := s.shown(ctx, candidates, wanted)
	if err != nil {
		return nil, false, err
	}
	var fit []string
	var sure int64 // messages that are in the time
	for _, id := range candidates {
		thread, ok := shown[id]
		if !ok || !filter.Before.IsZero() && !thread.FirstAt.Before(filter.Before) {
			continue
		}
		fit = append(fit, id)
		if !thread.FirstAt.IsZero() && !thread.FirstAt.Before(filter.Since) && (filter.Before.IsZero() || thread.LastAt.Before(filter.Before)) {
			sure += thread.Count
		}
	}
	if sure > maxNamed {
		return nil, false, nil
	}
	found := make([][]string, len(fit))
	var total atomic.Int64
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(atOnce)
	for i, id := range fit {
		group.Go(func() (err error) {
			if total.Load() > maxNamed {
				return nil
			}
			found[i], err = threads.MessageIDs(ctx, s.Rows, s.Table, s.Account, id, filter.Since, filter.Before, maxNamed+1)
			total.Add(int64(len(found[i])))
			return err
		})
	}
	if err := group.Wait(); err != nil || total.Load() > maxNamed {
		return nil, false, err
	}
	return slices.Concat(found...), true, nil
}

// fewest reads which threads are in the lists of each way, and gives those of the way with the fewest, each once. Their last
// message isn't from before since. All is false if every way has too many.
func (s Search) fewest(ctx context.Context, since time.Time, ways [][]string) (ids []string, all bool, err error) {
	found := make([][][]string, len(ways))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(atOnce)
	for i, way := range ways {
		found[i] = make([][]string, len(way))
		for j, list := range way {
			group.Go(func() (err error) {
				found[i][j], err = lists.IDs(ctx, s.Rows, s.Table, s.Account, list, since, maxListed)
				return err
			})
		}
	}
	if err := group.Wait(); err != nil {
		return nil, false, err
	}
	for _, parts := range found {
		if way := slices.Concat(parts...); len(way) <= maxListed && (!all || len(way) < len(ids)) {
			ids, all = way, true
		}
	}
	had := map[string]bool{}
	return slices.DeleteFunc(ids, func(id string) bool {
		again := had[id] // a thread that moves while its lists are read can be there twice
		had[id] = true
		return again
	}), all, nil
}

// among searches only these messages, in groups, so that it misses none.
func (s Search) among(ctx context.Context, text string, filter searchindex.Filter, wanted Wanted, named []string) (Found, error) {
	if len(named) == 0 {
		return Found{ByMeaning: true}, nil // there is nothing that a model could help to find
	}
	var filters []searchindex.Filter
	for some := range slices.Chunk(named, inGroup) {
		part := filter
		part.Messages = some
		filters = append(filters, part)
	}
	var messages []searchindex.Found
	var found Found
	var err error
	if len(filters) == 1 && isLookup(text) {
		messages, found, err = s.lookup(ctx, text, filters[0], usual.lookup)
	} else {
		messages, found, err = s.inGroups(ctx, text, filters)
	}
	if err != nil {
		return Found{}, err
	}
	found.Threads, err = s.threads(ctx, messages[:min(len(messages), usual.messages)], wanted)
	return found, err
}

// inGroups searches with each filter, and gives the best of all first. No message fits two of them.
func (s Search) inGroups(ctx context.Context, text string, filters []searchindex.Filter) ([]searchindex.Found, Found, error) {
	words, meaning := make([][]searchindex.Found, len(filters)), make([][]searchindex.Found, len(filters))
	group, both := errgroup.WithContext(ctx)
	group.SetLimit(atOnce + 1)
	for i, filter := range filters {
		group.Go(func() (err error) {
			words[i], err = s.Index.ByWords(both, text, inGroup, filter)
			return err
		})
	}
	vector := s.vector(ctx, text)
	if vector != nil {
		for i, filter := range filters {
			group.Go(func() (err error) {
				meaning[i], err = s.Index.ByMeaning(both, vector, eachTime, filter)
				return err
			})
		}
	}
	if err := group.Wait(); err != nil {
		return nil, Found{}, err
	}
	byWords, byMeaning := best(words), nearest(meaning)
	about := Found{ByMeaning: vector != nil}
	if isLookup(text) { // AWS can't merge several groups
		return wordsFirst(byWords, byMeaning), about, nil
	}
	return merge(byWords[:min(len(byWords), usual.messages)], byMeaning[:min(len(byMeaning), usual.messages)]), about, nil
}

// best makes one list of several searches by words, which have no message in common.
func best(found [][]searchindex.Found) []searchindex.Found {
	all := slices.Concat(found...)
	slices.SortStableFunc(all, func(a, b searchindex.Found) int { return cmp.Compare(b.Score, a.Score) })
	return all
}

// wordsFirst gives what has the words, and then the rest.
func wordsFirst(words, meaning []searchindex.Found) []searchindex.Found {
	at := map[string]int{}
	for i, f := range words {
		at[f.Message] = i
	}
	all := slices.Clone(words)
	for _, f := range meaning {
		if i, had := at[f.Message]; had {
			all[i].Meaning = true
		} else {
			all = append(all, f)
		}
	}
	return all
}
