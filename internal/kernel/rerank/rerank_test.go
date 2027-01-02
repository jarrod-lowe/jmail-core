package rerank

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/jarrod-lowe/jmail-core/internal/reranktest"
)

func orderOf(ctx context.Context, t *testing.T, fake *reranktest.Reranker, query string, texts ...string) ([]int, error) {
	t.Helper()
	got, err := Order(ctx, bedrockruntime.NewFromConfig(fake.Config()), reranktest.Model, query, texts)
	if err != nil && (strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), query) || strings.Contains(err.Error(), "arn:")) {
		t.Errorf("the error gives away what it shouldn't: %v", err)
	}
	return got, err
}

func TestTheBestTextIsFirst(t *testing.T) {
	fake := reranktest.New(t)
	fake.Score = func(text string) float64 { return map[string]float64{"b": 0.9, "d": 0.5, "a": 0.1, "c": 0.1}[text] }
	got, err := orderOf(t.Context(), t, fake, "a roof", "a", "b", "c", "d")
	if err != nil || !reflect.DeepEqual(got, []int{1, 3, 0, 2}) {
		t.Errorf("the order is %v, with the error %v", got, err)
	}
	if want := []reranktest.Request{{Query: "a roof", Documents: []string{"a", "b", "c", "d"}, Version: 2}}; !reflect.DeepEqual(fake.Requests(), want) {
		t.Errorf("it asked %+v", fake.Requests())
	}
}

func TestAnAnswerThatIsNotAboutTheTexts(t *testing.T) {
	type results = []reranktest.Result
	for name, c := range map[string]struct {
		answer results
		want   []int
	}{
		"only some": {results{{Index: 2, Score: 0.5}}, []int{2, 0, 1}},
		"below 0":   {results{{Index: 1, Score: -1}, {Index: 2, Score: -2}}, []int{1, 2, 0}},
		"none":      {results{}, nil},
		"too high":  {results{{Index: 3, Score: 1}}, nil},
		"too low":   {results{{Index: -1, Score: 1}}, nil},
		"twice":     {results{{Index: 1, Score: 1}, {Index: 1, Score: 0.5}}, nil},
	} {
		fake := reranktest.New(t)
		fake.Answer = func(results) results { return c.answer }
		got, err := orderOf(t.Context(), t, fake, "a roof", "a", "b", "c")
		if !reflect.DeepEqual(got, c.want) || (err != nil) != (c.want == nil) {
			t.Errorf("%s: the order is %v, with the error %v", name, got, err)
		}
	}
}

func TestALongTextIsCut(t *testing.T) {
	for _, c := range []struct {
		query, text string
		want        int // bytes
	}{
		{strings.Repeat("q", 100), strings.Repeat("a", 5000), 1100},
		{strings.Repeat("q", 100), strings.Repeat("a", 1100), 1100},
		{strings.Repeat("q", 1000), strings.Repeat("a", 5000), 600},
		{strings.Repeat("語", 40), strings.Repeat("語", 5000), 1080},
		{"q", strings.Repeat("語", 5000), 1197}, // no part of a character
	} {
		fake := reranktest.New(t)
		if _, err := orderOf(t.Context(), t, fake, c.query, c.text); err != nil {
			t.Fatal(err)
		}
		if sent := fake.Requests()[0].Documents[0]; len(sent) != c.want || !utf8.ValidString(sent) || !strings.HasPrefix(c.text, sent) {
			t.Errorf("of %d bytes, for a search of %d, it sent %d", len(c.text), len(c.query), len(sent))
		}
	}
}

func TestTheModelRefusesOrIsSlow(t *testing.T) {
	fake := reranktest.New(t)
	fake.Refuse = "AccessDeniedException"
	if _, err := orderOf(t.Context(), t, fake, "a roof", "a", "b"); err == nil || !strings.Contains(err.Error(), "AccessDeniedException") {
		t.Errorf("the error is %v", err)
	}
	fake = reranktest.New(t)
	fake.Wait = func(r *http.Request) { <-r.Context().Done() }
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := orderOf(ctx, t, fake, "a roof", "a", "b"); err == nil || !strings.Contains(err.Error(), "no time left") {
		t.Errorf("the error is %v", err)
	}
}
