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
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"golang.org/x/sync/errgroup"
)

const (
	maxMessages = 100 // of each list, and of both together. It is also the most rows that one read takes
	maxVectors  = 300 // for maxMessages, as a message has several
	maxLookup   = 50  // vectors, as in the search trial. AWS's own order changes with the number, so this isn't a page size
	maxThreads  = 50
	maxShown    = 10 // messages of a thread

	// How long the model may take, retries included. Without its vector, a search is by words alone.
	embedTime = 3 * time.Second
)

// How much a place in each list counts. The trial measured these, with reranking after them, which is still to come.
const (
	wordsWeight   = 0.3
	meaningWeight = 0.7
)

// Found is what a search found.
type Found struct {
	Threads   []Thread // the best first
	ByMeaning bool     // whether the search by meaning worked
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
	Index   searchindex.Searcher
}

// Run looks for a text, which has something in it. Nothing that it logs, and no error, has any of the text.
func (s Search) Run(ctx context.Context, text string) (Found, error) {
	messages, byMeaning, err := s.messages(ctx, text)
	if err != nil {
		return Found{}, err
	}
	threads, err := s.threads(ctx, messages[:min(len(messages), maxMessages)])
	return Found{threads, byMeaning}, err
}

// messages gives the messages that were found, the best first, and whether the search by meaning worked.
func (s Search) messages(ctx context.Context, text string) (found []searchindex.Found, byMeaning bool, err error) {
	if isLookup(text) {
		vector := s.vector(ctx, text)
		if vector == nil {
			found, err = s.Index.ByWords(ctx, text, maxLookup)
		} else {
			found, err = s.Index.ByBoth(ctx, text, vector, maxLookup)
		}
		return found, vector != nil, err
	}
	var words, meaning []searchindex.Found
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() (err error) {
		words, err = s.Index.ByWords(ctx, text, maxMessages)
		return err
	})
	group.Go(func() (err error) {
		vector := s.vector(ctx, text)
		if vector == nil {
			return nil
		}
		byMeaning = true
		meaning, err = s.Index.ByMeaning(ctx, vector, maxVectors)
		return err
	})
	err = group.Wait()
	return merge(words, meaning[:min(len(meaning), maxMessages)]), byMeaning, err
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

// threads gives the threads of messages, as they are now, each where its best message is. It leaves out what is gone, and what
// is in trash or spam. The index knows of neither.
func (s Search) threads(ctx context.Context, messages []searchindex.Found) ([]Thread, error) {
	keys := make([]rows.Item, len(messages))
	for i, m := range messages {
		keys[i] = rows.MessageKey(s.Account, m.Message)
	}
	found, err := rows.ReadBatch(ctx, s.Rows, s.Table, keys, []string{rows.PK, "thread"})
	if err != nil {
		return nil, fmt.Errorf("the messages that were found: %w", err)
	}
	threadOf := map[string]string{}
	for _, row := range found {
		threadOf[strings.TrimPrefix(text(row[rows.PK]), rows.MessagePartition(s.Account, ""))] = text(row["thread"])
	}
	var all []Thread
	at := map[string]int{}
	for _, m := range messages {
		id := threadOf[m.Message]
		if id == "" {
			continue
		}
		i, had := at[id]
		if !had {
			i = len(all)
			at[id], all = i, append(all, Thread{})
			all[i].ID = id
		}
		if t := &all[i]; len(t.Messages) < maxShown {
			t.Messages = append(t.Messages, m.Message)
		}
		all[i].Words, all[i].Meaning = all[i].Words || m.Words, all[i].Meaning || m.Meaning
	}
	keys = keys[:0]
	for _, t := range all {
		keys = append(keys, rows.ThreadKey(s.Account, t.ID))
	}
	if found, err = rows.ReadBatch(ctx, s.Rows, s.Table, keys, lists.Shown); err != nil {
		return nil, fmt.Errorf("the threads that were found: %w", err)
	}
	for _, row := range found {
		thread, err := lists.Show(s.Account, row)
		if err != nil {
			return nil, err
		}
		all[at[thread.ID]].Thread = thread
	}
	all = slices.DeleteFunc(all, func(t Thread) bool { // one that is gone has no place, and neither has one that is in no list
		return t.Place == "" || t.Place == labels.Trash || t.Place == labels.Spam
	})
	return all[:min(len(all), maxThreads)], nil
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}
