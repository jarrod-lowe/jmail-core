// Package reranktest stands in for Cohere Rerank, the model in Bedrock that says which texts answer a search best, in tests.
package reranktest

import (
	"cmp"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
)

// Model is the ID of the only model that it knows, and Region where that is.
const (
	Model  = "arn:aws:bedrock:us-west-2:000000000000:application-inference-profile/made-up"
	Region = "us-west-2"
)

// Request is what it was asked.
type Request struct {
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	Version   int      `json:"api_version"`
}

// Result is what it says of one text.
type Result struct {
	Index int     `json:"index"`
	Score float64 `json:"relevance_score"`
}

// Reranker stands in for the model. Set the fields before the first request.
type Reranker struct {
	// Score says how good a text is. Without it, each is a little worse than the one before.
	Score func(text string) float64
	// Answer changes what it says, if it isn't nil.
	Answer func([]Result) []Result
	// Refuse is the code of the error that it gives each time, if it isn't empty.
	Refuse string
	// Wait is called before each answer, if it isn't nil.
	Wait func(*http.Request)

	t   testing.TB
	mu  sync.Mutex
	got []Request
}

// New is for a test.
func New(t testing.TB) *Reranker { return &Reranker{t: t} }

// Config is for a client of Bedrock in Oregon alone.
func (m *Reranker) Config() aws.Config {
	none := http.NotFoundHandler()
	config := awstest.New(m.t, none, none).WithOregon(m).Config()
	config.Region = Region
	return config
}

// Requests are those that arrived so far, and those that it refused too.
func (m *Reranker) Requests() []Request {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.got)
}

func (m *Reranker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var asked Request
	body, err := io.ReadAll(r.Body)
	if err != nil { // whoever asked has given up
		return
	}
	if err := json.Unmarshal(body, &asked, json.RejectUnknownMembers(true)); err != nil {
		m.t.Errorf("the stand-in for the reranker can't read the request: %v", err)
	}
	if path, err := url.PathUnescape(r.URL.EscapedPath()); err != nil || path != "/model/"+Model+"/invoke" {
		m.t.Errorf("the stand-in for the reranker was asked for %s", path)
	}
	if asked.Query == "" || len(asked.Documents) == 0 || slices.Contains(asked.Documents, "") || asked.Version != 2 {
		m.t.Errorf("the stand-in for the reranker was asked with %d texts and version %d", len(asked.Documents), asked.Version)
	}
	m.mu.Lock()
	m.got = append(m.got, asked)
	m.mu.Unlock()
	if m.Wait != nil {
		m.Wait(r)
	}
	w.Header().Set("Content-Type", "application/json")
	if m.Refuse != "" {
		w.Header().Set("X-Amzn-Errortype", m.Refuse)
		w.WriteHeader(http.StatusForbidden)
		_ = json.MarshalWrite(w, map[string]any{"message": "secret"})
		return
	}
	results := make([]Result, len(asked.Documents))
	for i, text := range asked.Documents {
		results[i] = Result{i, 1 / float64(i+1)}
		if m.Score != nil {
			results[i].Score = m.Score(text)
		}
	}
	slices.SortStableFunc(results, func(a, b Result) int { return cmp.Compare(b.Score, a.Score) })
	if m.Answer != nil {
		results = m.Answer(results)
	}
	_ = json.MarshalWrite(w, map[string]any{"results": results})
}
