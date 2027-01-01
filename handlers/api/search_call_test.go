package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/titantest"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// finder is the member of an account with one message, which says "roof", in its index.
type finder struct {
	*reader
	message, thread string
	vectors         *vectortest.Vectors
	titan           *titantest.Titan
}

func newFinder(t *testing.T) *finder {
	t.Helper()
	w := threadstest.New(t, "a1")
	stored := w.Store(contract.Content{}, nil)
	f := &finder{newReader(t, w), stored.MessageID, stored.ThreadID, vectortest.New(t), titantest.New(t)}
	client := s3vectors.NewFromConfig(f.vectors.Config())
	if _, err := searchindex.Ensure(t.Context(), client, "made-up-vectors", "a1", "en"); err != nil {
		t.Fatal(err)
	}
	if err := searchindex.Put(t.Context(), client, "made-up-vectors", "a1", "en",
		searchindex.Message{ID: f.message, Type: "madeup", At: threadstest.At, Text: "roof"}, []chunks.Chunk{{Key: "0"}}, [][]float32{titantest.Vector("roof")},
	); err != nil {
		t.Fatal(err)
	}
	return f
}

// SearchIndex reaches the index and the model, and no rows or files.
func (f *finder) SearchIndex(_ context.Context, id string) (aws.Config, error) {
	if id != "a1" {
		return aws.Config{}, limits.ErrRefused
	}
	none := http.NotFoundHandler()
	return awstest.New(f.t, none, none).WithVectors(f.vectors).WithModels(f.titan).Config(), nil
}

func searchFor(t *testing.T, caller limits.Limits, text string) (calls.SearchResults, apitest.Reply) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		t.Fatal(err)
	}
	reply := sendBody(t, caller, postSearch, map[string]string{"acct": "a1"}, "", string(body), claims())
	apitest.Check(t, "search", reply)
	var got calls.SearchResults
	if reply.Status == http.StatusOK {
		if err := json.Unmarshal([]byte(reply.Body), &got); err != nil {
			t.Fatal(err)
		}
	}
	return got, reply
}

func TestSearch(t *testing.T) {
	f := newFinder(t)
	for text, by := range map[string][]calls.SearchResultFoundByItem{
		" the roof\n": {"words", "meaning"}, `"roof"`: {"words", "meaning"}, "tiles": {"meaning"},
		strings.Repeat("ā", 1000): {"meaning"},
	} {
		got, reply := searchFor(t, f, text)
		if len(got.Results) != 1 || !got.SearchedByMeaning || reply.CacheControl != "no-store" {
			t.Fatalf("for %q the reply is %d %s", text, reply.Status, reply.Body)
		}
		if one := got.Results[0]; one.Thread.Id != f.thread || one.Thread.Subject != "Made up" ||
			!slices.Equal(one.Messages, []string{f.message}) || !slices.Equal(one.FoundBy, by) {
			t.Errorf("for %q it found %+v", text, one)
		}
	}
	if sent := f.titan.Texts(); !slices.Contains(sent, "the roof") {
		t.Errorf("the model got %q", sent)
	}
}

func TestSearchWithoutTheModel(t *testing.T) {
	f := newFinder(t)
	f.titan.Refuse = func(string) string { return "AccessDeniedException" }
	got, _ := searchFor(t, f, "roof")
	if len(got.Results) != 1 || got.SearchedByMeaning || !slices.Equal(got.Results[0].FoundBy, []calls.SearchResultFoundByItem{"words"}) {
		t.Errorf("it found %+v", got)
	}
	if got, reply := searchFor(t, f, "tiles"); len(got.Results) != 0 || reply.Body != `{"results":[],"searchedByMeaning":false}` {
		t.Errorf("the reply is %s", reply.Body)
	}
}

func TestSearchForNothing(t *testing.T) {
	f := newFinder(t)
	for _, text := range []string{"", " ", "\t\n\u00a0\u3000", strings.Repeat("a", 1001)} {
		if _, reply := searchFor(t, f, text); reply.Status != http.StatusBadRequest ||
			!sameJSON(t, reply.Body, `{"error":{"fields":[{"in":"body","name":"/text"}],"kind":"invalidRequest"}}`) {
			t.Errorf("for %d characters the reply is %d %s", len(text), reply.Status, reply.Body)
		}
	}
	if len(f.titan.Texts()) != 0 || f.vectors.Asked("QueryVectors") != 0 {
		t.Error("it searches")
	}
}

func TestSearchInAnotherAccount(t *testing.T) {
	caller := &member{t: t, accounts: []string{"a1"}}
	reply, err := newHandler(t).Search(t.Context(), calls.SearchRequest{Acct: "a2", Body: calls.SearchText{Text: "roof"}}, caller)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reply.(calls.Search404); !ok || got.Body.Error.Kind != "notFound" {
		t.Errorf("the reply is %#v", reply)
	}
	apitest.Check(t, "search", apitest.Returned(t, reply))
}

// rdk logs the error of a method.
func TestASearchThatFailsSaysNothingOfTheText(t *testing.T) {
	f := newFinder(t)
	f.vectors.Refuse = func(vectortest.Request) string { return "InternalServerException" }
	for _, text := range []string{"private", "private 1a"} {
		_, err := newHandler(t).Search(t.Context(), calls.SearchRequest{Acct: "a1", Body: calls.SearchText{Text: text}}, f)
		if err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "secret") {
			t.Errorf("the error is %v", err)
		}
	}
}
