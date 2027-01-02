// Package rerank asks Cohere's model which of some texts answer a search best. Each request costs money, and the texts leave
// Australia: "Rerank" in SEARCH-DESIGN.md says how much, and why.
package rerank

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/smithy-go"
)

// Most is how many texts a request can have and cost no more than one search. In the search trial, 50 did as well as 100.
const Most = 50

// How long a text and what is looked for can be together, and the least that is sent of a text, however long that is. AWS counts
// in parts of 500 tokens, and 100 parts are one search. These are bytes, as in some scripts a character is more than one token. In
// English they are the trial's characters.
const (
	maxLength = 1200
	minLength = 600
)

const apiVersion = 2

var (
	errNotJSON = errors.New("the texts can't be written as JSON")
	errNotOurs = errors.New("the model's answer isn't about these texts")
)

type request struct {
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	Version   int      `json:"api_version"`
}

type answer struct {
	Results []struct {
		Index int     `json:"index"`
		Score float64 `json:"relevance_score"`
	} `json:"results"`
}

// Order gives the places of up to Most texts, that of the best first. It has each of them once. Of two that are as good, the one
// that came first is first, and what the model says nothing about is last. Only the start of a long text counts. The model is its
// ID, or the ARN of a profile for it. An error has nothing of what AWS said but its code.
func Order(ctx context.Context, client *bedrockruntime.Client, model, query string, texts []string) ([]int, error) {
	asked := request{Query: query, Documents: make([]string, len(texts)), Version: apiVersion}
	for i, text := range texts {
		asked.Documents[i] = first(max(maxLength-len(query), minLength), text)
	}
	body, err := json.Marshal(asked)
	if err != nil {
		return nil, errNotJSON // the cause could have some of the texts
	}
	reply, err := client.InvokeModel(ctx, &bedrockruntime.InvokeModelInput{
		ModelId: &model, Body: body, ContentType: aws.String("application/json"), Accept: aws.String("application/json"),
	})
	if err != nil {
		return nil, fmt.Errorf("put texts in order: %w", codeOf(err))
	}
	var got answer
	if err := json.Unmarshal(reply.Body, &got); err != nil {
		return nil, errNotOurs
	}
	return order(got, len(texts))
}

func order(got answer, texts int) ([]int, error) {
	scores := map[int]float64{}
	for _, one := range got.Results {
		if _, twice := scores[one.Index]; twice || one.Index < 0 || one.Index >= texts {
			return nil, errNotOurs
		}
		scores[one.Index] = one.Score
	}
	if len(scores) == 0 {
		return nil, errNotOurs
	}
	places := make([]int, texts)
	for i := range places {
		places[i] = i
	}
	slices.SortStableFunc(places, func(a, b int) int {
		scoreA, hasA := scores[a]
		scoreB, hasB := scores[b]
		if hasA != hasB {
			if hasA {
				return -1
			}
			return 1
		}
		return cmp.Compare(scoreB, scoreA)
	})
	return places, nil
}

// first is the start of a text, up to so many bytes, with no part of a character at its end.
func first(bytes int, text string) string {
	if len(text) <= bytes {
		return text
	}
	return strings.ToValidUTF8(text[:bytes], "")
}

// codeOf is the error with only the code of AWS's answer, or that there was none. The text of an error that isn't AWS's has the
// address that was asked, and that has the model's ARN.
func codeOf(err error) error {
	if refused, ok := errors.AsType[smithy.APIError](err); ok {
		return errors.New("AWS answered " + refused.ErrorCode())
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return errors.New("there was no time left")
	}
	return errors.New("AWS didn't answer")
}
