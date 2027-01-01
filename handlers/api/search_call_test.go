package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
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
	return searchWith(t, caller, string(body))
}

func searchWith(t *testing.T, caller limits.Limits, body string) (calls.SearchResults, apitest.Reply) {
	t.Helper()
	reply := sendBody(t, caller, postSearch, map[string]string{"acct": "a1"}, "", body, claims())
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
	reply, err := newHandler(t).Search(t.Context(), calls.SearchRequest{Acct: "a2", Body: calls.SearchQuery{Text: new("roof")}}, caller)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reply.(calls.Search404); !ok || got.Body.Error.Kind != "notFound" {
		t.Errorf("the reply is %#v", reply)
	}
	apitest.Check(t, "search", apitest.Returned(t, reply))
}

// newFinder's message is at threadstest.At, which is 2026-12-30T00:15:00.123Z, and from nobody.
func TestSearchWithFilters(t *testing.T) {
	f := newFinder(t)
	for filters, want := range map[string]int{
		`{}`:                                    1,
		`{"since":"2026-12-30T00:15:00.999Z"}`:  1, // the rest of a second is cut off
		`{"since":"2026-12-30T00:15:01Z"}`:      0,
		`{"before":"2026-12-30T00:15:00.999Z"}`: 0,
		`{"before":"2026-12-30T00:15:01Z"}`:     1,
		`{"since":"1970-01-01T00:00:00Z","before":"9999-12-31T23:59:59Z"}`: 1,
		`{"from":[{"kind":"madeup","value":"someone@madeup.example"}]}`:    0,
	} {
		for _, text := range []string{"roof", "roof 1a"} {
			got, reply := searchWith(t, f, `{"text":"`+text+`","filters":`+filters+`}`)
			if reply.Status != http.StatusOK || len(got.Results) != want || got.CompleteBackTo != nil {
				t.Errorf("for %s with %s the reply is %d %s", text, filters, reply.Status, reply.Body)
			}
		}
	}
}

func TestListingBySender(t *testing.T) {
	w := threadstest.New(t, "a1")
	var last string
	for i := range 51 {
		last = w.Store(contract.Content{}, func(e *contract.Envelope, _ *[]intake.File) {
			e.SortAt = threadstest.At.Add(time.Duration(i) * time.Minute)
			e.Participants = []contract.Participant{{Role: contract.RoleFrom, Address: contract.Address{Kind: "madeup", Value: "sam@madeup.example"}}}
		}).MessageID
	}
	f := &finder{reader: newReader(t, w), vectors: vectortest.New(t), titan: titantest.New(t)}
	got, reply := searchWith(t, f, `{"filters":{"from":[{"kind":"madeup","value":"sam@madeup.example"}]}}`)
	if len(got.Results) != 50 || got.Results[0].Messages[0] != last || got.Results[0].FoundBy == nil || len(got.Results[0].FoundBy) != 0 ||
		got.SearchedByMeaning || !strings.Contains(reply.Body, `"completeBackTo":"2026-12-30T00:15:01Z"`) {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
}

func TestWrongFilters(t *testing.T) {
	f := newFinder(t)
	sam := `"from":[{"kind":"madeup","value":"sam@madeup.example"}]`
	for body, field := range map[string]string{
		`{}`:             "/text",
		`{"filters":{}}`: "/text",
		`{"filters":{"since":"2026-12-30T00:00:00Z"}}`:                                                "/text",
		`{"text":" ","filters":{` + sam + `}}`:                                                        "/text",
		`{"text":"a","filters":{"since":"2026-12-30T00:00:00Z","before":"2026-12-29T00:00:00Z"}}`:     "/filters/before",
		`{"text":"a","filters":{"since":"2026-12-30T00:00:00.1Z","before":"2026-12-30T00:00:00.9Z"}}`: "/filters/before",
		`{"text":"a","filters":{"before":"1970-01-01T00:00:00Z"}}`:                                    "/filters/before",
		`{"text":"a","filters":{"since":"1969-12-31T23:59:59Z"}}`:                                     "/filters/since",
		`{"text":"a","filters":{"since":"2026-12-30"}}`:                                               "/filters/since",
		`{"text":"a","filters":{"from":[]}}`:                                                          "/filters/from",
		`{"text":"a","filters":{"from":[{"kind":"madeup"}]}}`:                                         "/filters/from/0/value",
		`{"text":"a","filters":{"to":[]}}`:                                                            "/filters",
	} {
		_, reply := searchWith(t, f, body)
		if reply.Status != http.StatusBadRequest || !sameJSON(t, reply.Body, `{"error":{"fields":[{"in":"body","name":"`+field+`"}],"kind":"invalidRequest"}}`) {
			t.Errorf("for %s the reply is %d %s", body, reply.Status, reply.Body)
		}
	}
	if len(f.titan.Texts()) != 0 || f.vectors.Asked("QueryVectors") != 0 {
		t.Error("it searches")
	}
}

// rdk logs the error of a method.
func TestASearchThatFailsSaysNothingOfTheText(t *testing.T) {
	f := newFinder(t)
	f.vectors.Refuse = func(vectortest.Request) string { return "InternalServerException" }
	for _, text := range []string{"private", "private 1a"} {
		_, err := newHandler(t).Search(t.Context(), calls.SearchRequest{Acct: "a1", Body: calls.SearchQuery{Text: &text}}, f)
		if err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "secret") {
			t.Errorf("the error is %v", err)
		}
	}
}
