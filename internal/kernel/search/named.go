package search

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"golang.org/x/sync/errgroup"
)

// The index doesn't have a thread's place, its labels or whether it is unseen. So a search that goes by those looks up the
// messages of such threads first, and names them. If there are too many, those of the filter's senders may be
// few enough. "Filters" in SEARCH-DESIGN.md says more.
const (
	maxNamed  = 500  // messages
	maxListed = 1000 // threads, whose rows are read to see whether they are as wanted
	inGroup   = 50   // messages that one search names. AWS takes up to 100 conditions, and the senders and times are some too
)

// Wanted is what a thread has to be now for its messages to be found.
type Wanted struct {
	Places []string // it is in one of these, or with none in any but trash and spam
	Labels []string // it has all of these, which can be labels.Flagged too
	Unseen bool     // it is unseen. False is any
}

func (w Wanted) isEmpty() bool { return len(w.Places) == 0 && len(w.Labels) == 0 && !w.Unseen }

func (w Wanted) has(thread lists.Thread) bool {
	switch {
	case thread.Place == "": // it is in no list
		return false
	case len(w.Places) == 0 && hidden(thread.Place), len(w.Places) > 0 && !slices.Contains(w.Places, thread.Place):
		return false
	}
	return (!thread.Seen || !w.Unseen) && !slices.ContainsFunc(w.Labels, func(id string) bool {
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
	if w.Unseen {
		ways = append(ways, []string{labels.Unseen})
	}
	return ways
}

// message is one that a search names.
type message struct {
	id      string
	vectors int64
}

// named gives all messages in threads that are as wanted, and in the time of the filter. All is false, and there are none, if
// there are too many of them or of their vectors, or too many threads to look at.
func (s Search) named(ctx context.Context, filter searchindex.Filter, wanted Wanted) (messages []message, all bool, err error) {
	candidates, all, err := s.fewest(ctx, filter.Since, wanted.lists())
	if err != nil || !all {
		return nil, false, err
	}
	shown, err := s.shown(ctx, candidates, wanted)
	if err != nil {
		return nil, false, err
	}
	var fit []lists.Thread
	var sure int64 // messages that are in the time
	for _, id := range candidates {
		thread, ok := shown[id]
		if !ok || !filter.Before.IsZero() && !thread.FirstAt.Before(filter.Before) {
			continue
		}
		fit = append(fit, thread)
		if !thread.FirstAt.IsZero() && !thread.FirstAt.Before(filter.Since) && (filter.Before.IsZero() || thread.LastAt.Before(filter.Before)) {
			sure += thread.Count
		}
	}
	if sure > maxNamed {
		return nil, false, nil
	}
	found := make([][]string, len(fit))
	var total atomic.Int64
	group, each := errgroup.WithContext(ctx)
	group.SetLimit(atOnce)
	for i, thread := range fit {
		if ids, known := few(thread, filter); known {
			found[i] = ids
			total.Add(int64(len(ids)))
			continue
		}
		group.Go(func() (err error) {
			if total.Load() > maxNamed {
				return nil
			}
			found[i], err = threads.MessageIDs(each, s.Rows, s.Table, s.Account, thread.ID, filter.Since, filter.Before, maxNamed+1)
			total.Add(int64(len(found[i])))
			return err
		})
	}
	if err := group.Wait(); err != nil || total.Load() > maxNamed {
		return nil, false, err
	}
	messages, err = s.sized(ctx, slices.Concat(found...))
	var vectors int64
	for _, m := range messages {
		vectors += m.vectors
	}
	if err != nil || vectors > inWindows {
		return nil, false, err
	}
	return messages, true, nil
}

// ofSenders gives all messages that are from the filter's senders and in its time, in threads that are as wanted. All is false,
// and there are none, if there are too many of them or of their vectors, or too many from the senders to read. It can't know of
// mail from before there were rows for each address.
func (s Search) ofSenders(ctx context.Context, filter searchindex.Filter, wanted Wanted) (messages []message, all bool, err error) {
	from := s.newest(filter)
	known := map[string]lists.Thread{} // with no ID if it isn't as wanted
	var vectors int64
	for more := true; more; {
		taken, err := from.take(ctx, atATime)
		if err != nil || !from.backTo.IsZero() {
			return nil, false, err
		}
		more = len(taken) == atATime
		if err := s.look(ctx, taken, wanted, known); err != nil {
			return nil, false, err
		}
		for _, m := range taken {
			if known[m.Thread].ID != "" {
				messages = append(messages, message{m.ID, max(m.Vectors, 1)})
				vectors += max(m.Vectors, 1)
			}
		}
		if len(messages) > maxNamed || vectors > inWindows {
			return nil, false, nil
		}
	}
	return messages, true, nil
}

// few gives the messages of a thread that are in the time of the filter, if its own row names all that it has: up to two. Most
// threads are so short, and one read for each of hundreds would take seconds.
func few(thread lists.Thread, filter searchindex.Filter) (ids []string, known bool) {
	if thread.First == "" || thread.Last == "" || thread.Count != 1 && thread.Count != 2 || (thread.Count == 1) != (thread.First == thread.Last) {
		return nil, false
	}
	in := func(at time.Time) bool {
		return !at.Before(filter.Since) && (filter.Before.IsZero() || at.Before(filter.Before))
	}
	if in(thread.LastAt) {
		ids = append(ids, thread.Last)
	}
	if thread.Count == 2 && in(thread.FirstAt) {
		ids = append(ids, thread.First)
	}
	return ids, true
}

// sized reads how many vectors each message has.
func (s Search) sized(ctx context.Context, ids []string) ([]message, error) {
	keys := make([]rows.Item, len(ids))
	for i, id := range ids {
		keys[i] = rows.MessageKey(s.Account, id)
	}
	found, err := rows.ReadAll(ctx, s.Rows, s.Table, keys, []string{rows.PK, "vectors"})
	if err != nil {
		return nil, fmt.Errorf("the messages to search: %w", err)
	}
	vectors := map[string]int64{}
	for _, row := range found {
		if count, ok := row["vectors"].(*types.AttributeValueMemberN); ok {
			if vectors[text(row[rows.PK])], err = strconv.ParseInt(count.Value, 10, 64); err != nil {
				return nil, errors.New("a message has no number of vectors")
			}
		}
	}
	messages := make([]message, len(ids))
	for i, id := range ids {
		messages[i] = message{id, max(vectors[text(keys[i][rows.PK])], 1)} // mail from before they were counted has no number
	}
	return messages, nil
}

// grouped splits messages so that a search by meaning that names one group misses none: it has up to 100 vectors, or only one
// message.
func grouped(messages []message) (groups [][]string) {
	messages = slices.Clone(messages)
	slices.SortStableFunc(messages, func(a, b message) int { return cmp.Compare(b.vectors, a.vectors) }) // it takes fewer groups then
	var now int64
	for _, m := range messages {
		if last := len(groups) - 1; last >= 0 && now+m.vectors <= inWindow && len(groups[last]) < inGroup {
			groups[last], now = append(groups[last], m.id), now+m.vectors
		} else {
			groups, now = append(groups, []string{m.id}), m.vectors
		}
	}
	return groups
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
func (s Search) among(ctx context.Context, text string, filter searchindex.Filter, wanted Wanted, named []message) (Found, error) {
	if len(named) == 0 {
		return Found{ByMeaning: true}, nil // there is nothing that a model could help to find
	}
	ids := make([]string, len(named))
	for i, m := range named {
		ids[i] = m.id
	}
	with := func(groups [][]string) []searchindex.Filter {
		filters := make([]searchindex.Filter, len(groups))
		for i, group := range groups {
			filters[i] = filter
			filters[i].Messages = group
		}
		return filters
	}
	// A search by words misses none, however many vectors there are.
	forWords, forMeaning := with(slices.Collect(slices.Chunk(ids, inGroup))), with(grouped(named))
	var messages []searchindex.Found
	var found Found
	var err error
	if len(forMeaning) == 1 && isLookup(text) {
		messages, found, err = s.lookup(ctx, text, forMeaning[0], usual.lookup)
	} else {
		messages, found, err = s.inGroups(ctx, text, forWords, forMeaning)
	}
	if err != nil {
		return Found{}, err
	}
	found.Threads, found.Reranked, err = s.threads(ctx, text, messages[:min(len(messages), usual.messages)], wanted)
	return found, err
}

// inGroups searches with each filter, and gives the best of all first. No message fits two of the same kind.
func (s Search) inGroups(ctx context.Context, text string, forWords, forMeaning []searchindex.Filter) ([]searchindex.Found, Found, error) {
	words, meaning := make([][]searchindex.Found, len(forWords)), make([][]searchindex.Found, len(forMeaning))
	group, both := errgroup.WithContext(ctx)
	group.SetLimit(atOnce + 1)
	for i, filter := range forWords {
		group.Go(func() (err error) {
			words[i], err = s.Index.ByWords(both, text, inGroup, filter)
			return err
		})
	}
	vector := s.vector(ctx, text)
	if vector != nil {
		for i, filter := range forMeaning {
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
