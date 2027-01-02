package searchindex

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/types"
)

// Found is a message that a search found.
type Found struct {
	Message string
	Words   bool // it has words of the text
	Meaning bool // one of its vectors is among the nearest
	// How far its nearest vector is. Only ByMeaning says so, and the results of several can be merged by it.
	Distance float32
	// How well it has the words, where more is better. Only ByWords says so, for the same use.
	Score float64
}

// Searcher searches the index of one account, for messages that fit a filter. AWS takes up to 1,024 characters of text. An
// account with no index has no mail yet, so nothing is found. An error has nothing of what AWS said but its code, and nothing
// of what was looked for.
type Searcher struct {
	Client            *s3vectors.Client
	Bucket            string
	Account, Language string
}

// ByWords gives up to n messages that have words of the text, the best first. Each has its text on one vector only.
func (s Searcher) ByWords(ctx context.Context, text string, n int, filter Filter) ([]Found, error) {
	return s.query(ctx, n, text, nil, filter)
}

// ByMeaning gives the messages of the n nearest vectors, each message where its nearest one is. There are fewer messages than
// vectors. If the filter fits many more than 100 vectors, AWS leaves some out and doesn't say so.
func (s Searcher) ByMeaning(ctx context.Context, vector []float32, n int, filter Filter) ([]Found, error) {
	return s.query(ctx, n, "", vector, filter)
}

// ByBoth has AWS search both ways, and merge what it finds. Its order depends on n, so ask for what is wanted and no more.
func (s Searcher) ByBoth(ctx context.Context, text string, vector []float32, n int, filter Filter) ([]Found, error) {
	return s.query(ctx, n, text, vector, filter)
}

func (s Searcher) query(ctx context.Context, n int, text string, vector []float32, filter Filter) ([]Found, error) {
	query := &s3vectors.QueryVectorsInput{
		VectorBucketName: &s.Bucket, IndexName: aws.String(Name(s.Account)), TopK: aws.Int32(int32(n)), Filter: filter.document(), //nolint:gosec // it is a small constant
	}
	if vector != nil {
		query.ReturnDistance = text == ""
		query.QueryVector = &types.VectorDataMemberFloat32{Value: vector}
	}
	if text != "" {
		for _, field := range textFields(s.Language) {
			query.QueryTexts = append(query.QueryTexts, types.QueryText{MetadataKey: field.MetadataKey, Text: &text})
		}
		query.ReturnScores = true
	}
	var all []Found
	at := map[string]int{}
	for {
		page, err := s.Client.QueryVectors(ctx, query)
		if _, missing := errors.AsType[*types.NotFoundException](err); missing {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("search an index: %w", codeOf(err))
		}
		for _, v := range page.Vectors {
			found := Found{Words: text != "", Meaning: vector != nil, Distance: aws.ToFloat32(v.Distance)}
			if scores := v.Scores; scores != nil && vector == nil {
				found.Score = scoreOf(scores.Bm25Scores)
			} else if scores != nil { // it is in doubt how the message was found. That the scores say so is what AWS documents
				found.Words = len(scores.Bm25Scores) > 0
				found.Meaning = scores.VectorDistance != nil || !found.Words
			}
			found.Message, _, _ = strings.Cut(aws.ToString(v.Key), "#") // as Put makes them
			if i, had := at[found.Message]; had {
				all[i].Words, all[i].Meaning = all[i].Words || found.Words, all[i].Meaning || found.Meaning
				continue
			}
			at[found.Message] = len(all)
			all = append(all, found)
		}
		if aws.ToString(page.NextToken) == "" { // AWS gives at most 100 in a page, however many are asked for
			return all, nil
		}
		query.NextToken = page.NextToken
	}
}

// scoreOf is how well a vector has the words of a search: the sum of its scores for each field. AWS doesn't say how it makes one
// order of the fields, so that this gives the same one has to be tested there.
func scoreOf(fields []types.Bm25Score) (sum float64) {
	for _, field := range fields {
		sum += float64(aws.ToFloat32(field.Score))
	}
	return sum
}
