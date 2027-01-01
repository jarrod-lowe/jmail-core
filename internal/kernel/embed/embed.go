// Package embed gets the vectors of texts from Titan, for search. Each call costs money: "What was measured" in
// SEARCH-DESIGN.md says how much. A search has to embed what somebody looks for in the same way.
package embed

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/smithy-go"
	"golang.org/x/sync/errgroup"
)

// Dimensions is how many numbers a vector has.
const Dimensions = 1024

const (
	atOnce    = 4      // requests, which keeps a long message in time without much memory
	maxLength = 30_000 // characters. Titan takes 8,192 tokens, which is usually more than this
	minLength = 500    // characters, below which a text isn't shortened any further
)

var (
	errNotJSON = errors.New("a text can't be written as JSON")
	errNotOurs = errors.New("the model's answer isn't a vector like ours")
)

// Vectors are those of some texts, in the same order, and what Titan counted to make them.
type Vectors struct {
	Of     [][]float32
	Tokens int64
}

type request struct {
	Text       string `json:"inputText"`
	Dimensions int    `json:"dimensions"`
	Normalize  bool   `json:"normalize"`
}

type answer struct {
	Vector []float32 `json:"embedding"`
	Tokens int64     `json:"inputTextTokenCount"`
}

// Texts gives the vector of each text. The model is its ID, or the ARN of a profile for it. An error has nothing of what AWS
// said but its code.
func Texts(ctx context.Context, client *bedrockruntime.Client, model string, texts []string) (Vectors, error) {
	vectors := Vectors{Of: make([][]float32, len(texts))}
	var tokens atomic.Int64
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(atOnce)
	for i, text := range texts {
		group.Go(func() error {
			got, err := one(ctx, client, model, text)
			vectors.Of[i] = got.Vector
			tokens.Add(got.Tokens)
			return err
		})
	}
	err := group.Wait()
	vectors.Tokens = tokens.Load()
	return vectors, err
}

func one(ctx context.Context, client *bedrockruntime.Client, model, text string) (answer, error) {
	if text == "" {
		text = " " // Titan takes no empty one
	}
	length := utf8.RuneCountInString(text)
	if length > maxLength {
		text, length = first(maxLength, text), maxLength
	}
	for {
		got, err := ask(ctx, client, model, text)
		if err == nil {
			return got, nil
		}
		if !tooManyTokens(err) || length/2 < minLength {
			return answer{}, fmt.Errorf("get the vector of a text: %w", codeOf(err))
		}
		length /= 2
		text = first(length, text)
	}
}

func ask(ctx context.Context, client *bedrockruntime.Client, model, text string) (answer, error) {
	body, err := json.Marshal(request{Text: text, Dimensions: Dimensions, Normalize: true})
	if err != nil {
		return answer{}, errNotJSON // the cause could have some of the text
	}
	reply, err := client.InvokeModel(ctx, &bedrockruntime.InvokeModelInput{
		ModelId: &model, Body: body, ContentType: aws.String("application/json"), Accept: aws.String("application/json"),
	})
	if err != nil {
		return answer{}, err
	}
	var got answer
	if err := json.Unmarshal(reply.Body, &got); err != nil || len(got.Vector) != Dimensions {
		return answer{}, errNotOurs
	}
	return got, nil
}

// tooManyTokens goes by the text of the error, as its code is the same for anything that is wrong with a request.
func tooManyTokens(err error) bool {
	refused, ok := errors.AsType[smithy.APIError](err)
	return ok && refused.ErrorCode() == "ValidationException" && strings.Contains(strings.ToLower(refused.ErrorMessage()), "token")
}

// codeOf is the error with only the code of AWS's answer, or that there was none. The text of an error that isn't AWS's has the
// address that was asked, and that has the model's ARN.
func codeOf(err error) error {
	if refused, ok := errors.AsType[smithy.APIError](err); ok {
		return errors.New("AWS answered " + refused.ErrorCode())
	}
	if errors.Is(err, errNotJSON) || errors.Is(err, errNotOurs) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return errors.New("there was no time left")
	}
	return errors.New("AWS didn't answer")
}

// first is the start of a text that has more characters than that.
func first(characters int, text string) string {
	for i := range text {
		if characters == 0 {
			return text[:i]
		}
		characters--
	}
	return text
}
