package search

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/rerank"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
)

// How long a search waits for what messages say, and then for the model to put them in order, retries included. Without either,
// they stay as they were.
const (
	textsTime  = time.Second
	rerankTime = time.Second
)

// rerank puts the best of these messages in the order of the second model. The others follow as they were. It gives whether that
// worked, or nil if it isn't for this search: what is looked for in a lookup never leaves Australia.
func (s Search) rerank(ctx context.Context, text string, messages []searchindex.Found) ([]searchindex.Found, *bool) {
	if isLookup(text) || len(messages) < 2 {
		return messages, nil
	}
	best := messages[:min(len(messages), rerank.Most)]
	places, err := s.order(ctx, text, best)
	if err != nil {
		slog.WarnContext(ctx, "a search isn't reranked", "error", err)
		return messages, new(false)
	}
	ordered := make([]searchindex.Found, 0, len(messages))
	for _, place := range places {
		ordered = append(ordered, best[place])
	}
	return append(ordered, messages[len(best):]...), new(true)
}

// order gives the places of the messages, that of the best first. One that says nothing to the model, as it is no longer in the
// index, comes after the others.
func (s Search) order(ctx context.Context, text string, messages []searchindex.Found) ([]int, error) {
	ids := make([]string, len(messages))
	for i, m := range messages {
		ids[i] = m.Message
	}
	reading, cancel := context.WithTimeout(ctx, textsTime)
	defer cancel()
	says, err := s.Index.Texts(reading, ids)
	if err != nil {
		return nil, err
	}
	var texts []string
	var has, rest []int // the places of those with a text, and of the others
	for i, id := range ids {
		if said, ok := says[id]; ok {
			texts, has = append(texts, said), append(has, i)
		} else {
			rest = append(rest, i)
		}
	}
	if len(texts) == 0 {
		return nil, fmt.Errorf("none of %d messages is in the index", len(ids))
	}
	asking, cancel := context.WithTimeout(ctx, rerankTime)
	defer cancel()
	places, err := rerank.Order(asking, s.Reranker, s.RerankModel, text, texts)
	if err != nil {
		return nil, err
	}
	for i, place := range places {
		places[i] = has[place]
	}
	return slices.Concat(places, rest), nil
}
