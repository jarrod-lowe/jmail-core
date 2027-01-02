// Package search finds threads by what their messages say. "How a search runs" in docs/design/SEARCH-DESIGN.md says why it
// does it like this, and what was measured.
package search

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/embed"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"golang.org/x/sync/errgroup"
)

// depth is how much a search looks at.
type depth struct {
	messages int // of each list, and of both together
	vectors  int // for so many messages, as each has several
	lookup   int // vectors, for a lookup. AWS's own order changes with the number, so this isn't a page size
}

var (
	usual = depth{messages: 100, vectors: 300, lookup: 50}  // as in the search trial
	deep  = depth{messages: 300, vectors: 600, lookup: 150} // when many of them are to be dropped afterwards. Nobody has measured it
)

const (
	maxThreads = 50
	maxShown   = 10 // messages of a thread

	// How long the model may take, retries included. Without its vector, a search is by words alone.
	embedTime = 3 * time.Second
)

// How much a place in each list counts. The trial measured these, with reranking after them.
const (
	wordsWeight   = 0.3
	meaningWeight = 0.7
)

// Found is what a search found.
type Found struct {
	Threads   []Thread // the best first
	ByMeaning bool     // whether the search by meaning worked
	// The search looked at all that fits the filter from then on, and may have missed some from before. Zero if it looked at
	// all there is, and if nobody knows.
	BackTo time.Time
	// Too many messages are in threads that fit, and too many of those are from the senders, if the filter has any. So threads that
	// don't fit were dropped afterwards, and some that do may be missed.
	Incomplete bool
	// Whether the best messages are in the order of the second model, or nil if that wasn't asked.
	Reranked *bool
}

// Thread is a thread that was found.
type Thread struct {
	lists.Thread
	Messages       []string // the IDs of those that fit, the best first. There can be more
	Words, Meaning bool     // how they were found
}

// Search is for one account. Its clients need reach nothing else.
type Search struct {
	Account string
	Table   string
	Model   string // the ARN of the profile for the model that makes vectors
	Rows    *dynamodb.Client
	Models  *bedrockruntime.Client
	// The second model, which puts what was found in order, and its client, as it is in another Region.
	RerankModel string
	Reranker    *bedrockruntime.Client
	Index       searchindex.Searcher
}

// Run looks for a text among the messages that fit a filter, whose times are whole seconds, in threads that are as wanted. With
// no text, it lists those of the filter's senders, so there have to be some. Nothing that it logs, and no error, has any of the
// text or the filter.
func (s Search) Run(ctx context.Context, text string, filter searchindex.Filter, wanted Wanted) (Found, error) {
	if text == "" {
		return s.list(ctx, filter, wanted)
	}
	if wanted.isEmpty() {
		return s.find(ctx, text, filter, wanted, usual)
	}
	named, all, err := s.named(ctx, filter, wanted)
	if err == nil && !all && len(filter.From) > 0 { // second, as not all mail may have the rows that this goes by
		named, all, err = s.ofSenders(ctx, filter, wanted)
	}
	if err != nil {
		return Found{}, err
	}
	if all {
		return s.among(ctx, text, filter, wanted, named)
	}
	found, err := s.find(ctx, text, filter, wanted, deep)
	found.Incomplete, found.BackTo = true, time.Time{} // as there is no time from when on it has all that fits
	return found, err
}

// find searches among all messages that fit the filter, and drops the threads that aren't as wanted.
func (s Search) find(ctx context.Context, text string, filter searchindex.Filter, wanted Wanted, much depth) (Found, error) {
	messages, found, err := s.messages(ctx, text, filter, much)
	if err != nil {
		return Found{}, err
	}
	found.Threads, found.Reranked, err = s.threads(ctx, text, messages[:min(len(messages), much.messages)], wanted)
	return found, err
}

// messages gives the messages that were found, the best first, and all but the threads of what the search found.
func (s Search) messages(ctx context.Context, text string, filter searchindex.Filter, much depth) (found []searchindex.Found, about Found, err error) {
	if isLookup(text) {
		return s.lookup(ctx, text, filter, much.lookup)
	}
	var words, meaning []searchindex.Found
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() (err error) {
		words, err = s.Index.ByWords(ctx, text, much.messages, filter)
		return err
	})
	group.Go(func() (err error) {
		meaning, about, err = s.byMeaning(ctx, text, filter, much.vectors)
		return err
	})
	err = group.Wait()
	return merge(words, meaning[:min(len(meaning), much.messages)]), about, err
}

// lookup is one search of both kinds, which AWS merges, for up to this many vectors.
func (s Search) lookup(ctx context.Context, text string, filter searchindex.Filter, vectors int) (found []searchindex.Found, about Found, err error) {
	vector := s.vector(ctx, text)
	if vector == nil {
		found, err = s.Index.ByWords(ctx, text, vectors, filter)
	} else {
		found, err = s.Index.ByBoth(ctx, text, vector, vectors, filter)
	}
	return found, Found{ByMeaning: vector != nil}, err
}

// byMeaning gives the nearest messages, the nearest first. With a filter, it looks in several windows of time.
func (s Search) byMeaning(ctx context.Context, text string, filter searchindex.Filter, vectors int) (found []searchindex.Found, about Found, err error) {
	if filter.IsEmpty() { // AWS leaves none out then
		vector := s.vector(ctx, text)
		if vector == nil {
			return nil, Found{}, nil
		}
		found, err = s.Index.ByMeaning(ctx, vector, vectors, filter)
		return found, Found{ByMeaning: true}, err
	}
	var vector []float32
	var windows []window
	var backTo time.Time
	group, both := errgroup.WithContext(ctx)
	group.Go(func() error {
		vector = s.vector(both, text)
		return nil
	})
	group.Go(func() (err error) {
		windows, backTo, err = s.windows(both, filter)
		return err
	})
	if err = group.Wait(); err != nil || vector == nil {
		return nil, Found{}, err
	}
	found, err = s.inWindows(ctx, vector, filter, windows)
	return found, Found{ByMeaning: true, BackTo: backTo}, err
}

// vector is that of the text, or nil if the model doesn't give it.
func (s Search) vector(ctx context.Context, text string) []float32 {
	ctx, cancel := context.WithTimeout(ctx, embedTime)
	defer cancel()
	vectors, err := embed.Texts(ctx, s.Models, s.Model, []string{text})
	if err != nil {
		slog.WarnContext(ctx, "a search is by words alone", "error", err)
		return nil
	}
	return vectors.Of[0]
}

// merge puts two lists together. What is first in a list counts for much more than what is second, and so on. A message that
// a list doesn't have gets nothing from it. Of two that are as good, one found by meaning is first.
func merge(words, meaning []searchindex.Found) []searchindex.Found {
	var all []searchindex.Found
	at, score := map[string]int{}, map[string]float64{}
	for _, list := range []struct {
		of     []searchindex.Found
		weight float64
	}{{meaning, meaningWeight}, {words, wordsWeight}} {
		for i, f := range list.of {
			score[f.Message] += list.weight / float64(i+2) // 1, and the place counted from 1
			if j, had := at[f.Message]; had {
				all[j].Words, all[j].Meaning = true, true
				continue
			}
			at[f.Message] = len(all)
			all = append(all, f)
		}
	}
	slices.SortStableFunc(all, func(a, b searchindex.Found) int { return cmp.Compare(score[b.Message], score[a.Message]) })
	return all
}

// threads gives the threads of messages, as they are now, each where its best message is, and whether the messages were reranked.
// It leaves out what is gone, and what isn't as wanted, before any of it is sent to the second model. The index knows of neither.
func (s Search) threads(ctx context.Context, looked string, messages []searchindex.Found, wanted Wanted) ([]Thread, *bool, error) {
	keys := make([]rows.Item, len(messages))
	for i, m := range messages {
		keys[i] = rows.MessageKey(s.Account, m.Message)
	}
	found, err := rows.ReadAll(ctx, s.Rows, s.Table, keys, []string{rows.PK, "thread"})
	if err != nil {
		return nil, nil, fmt.Errorf("the messages that were found: %w", err)
	}
	threadOf := map[string]string{}
	var ids []string
	for _, row := range found {
		id := text(row["thread"])
		threadOf[strings.TrimPrefix(text(row[rows.PK]), rows.MessagePartition(s.Account, ""))] = id
		ids = append(ids, id)
	}
	slices.Sort(ids)
	shown, err := s.shown(ctx, slices.Compact(ids), wanted)
	if err != nil {
		return nil, nil, err
	}
	messages = slices.DeleteFunc(slices.Clone(messages), func(m searchindex.Found) bool { return shown[threadOf[m.Message]].ID == "" })
	messages, reranked := s.rerank(ctx, looked, messages)
	var all []Thread
	at := map[string]int{}
	for _, m := range messages {
		id := threadOf[m.Message]
		i, had := at[id]
		if !had {
			i = len(all)
			at[id], all = i, append(all, Thread{Thread: shown[id]})
		}
		if t := &all[i]; len(t.Messages) < maxShown {
			t.Messages = append(t.Messages, m.Message)
		}
		all[i].Words, all[i].Meaning = all[i].Words || m.Words, all[i].Meaning || m.Meaning
	}
	return all[:min(len(all), maxThreads)], reranked, nil
}

// shown gives threads as they are now, by their ID. It leaves out what is gone, and what isn't as wanted.
func (s Search) shown(ctx context.Context, ids []string, wanted Wanted) (map[string]lists.Thread, error) {
	keys := make([]rows.Item, len(ids))
	for i, id := range ids {
		keys[i] = rows.ThreadKey(s.Account, id)
	}
	found, err := rows.ReadAll(ctx, s.Rows, s.Table, keys, lists.Shown)
	if err != nil {
		return nil, fmt.Errorf("the threads that were found: %w", err)
	}
	all := map[string]lists.Thread{}
	for _, row := range found {
		thread, err := lists.Show(s.Account, row)
		if err != nil {
			return nil, err
		}
		if wanted.has(thread) {
			all[thread.ID] = thread
		}
	}
	return all, nil
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}
