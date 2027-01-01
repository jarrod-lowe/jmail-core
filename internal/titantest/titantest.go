// Package titantest stands in for Titan, the model in Bedrock that makes vectors of texts, in tests.
package titantest

import (
	"encoding/json/v2"
	"hash/fnv"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
)

// Model is the ID of the only model that it knows.
const Model = "arn:aws:bedrock:ap-southeast-2:000000000000:application-inference-profile/made-up"

const (
	dimensions = 1024
	maxLetters = 50_000 // the most characters that Titan takes, however few tokens they are
)

// Titan stands in for the model. Set the fields before the first request.
type Titan struct {
	// MaxTokens is the most that it takes, where each character is one. None is 8,192.
	MaxTokens int
	// Refuse gives the code of the error for a text, or nothing to let it through.
	Refuse func(text string) string

	t    testing.TB
	mu   sync.Mutex
	got  []string
	now  int
	most int
}

// New is for a test.
func New(t testing.TB) *Titan { return &Titan{t: t, MaxTokens: 8192} }

// Config is for a client of Bedrock alone.
func (m *Titan) Config() aws.Config {
	none := http.NotFoundHandler()
	return awstest.New(m.t, none, none).WithModels(m).Config()
}

// Texts are those that arrived so far, in the order that they did, and those that it refused too.
func (m *Titan) Texts() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.got)
}

// MostAtOnce is the most requests that there were at the same time.
func (m *Titan) MostAtOnce() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.most
}

// Vector is what it makes of a text: always the same, and another for each text.
func Vector(text string) []float32 {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(text))
	random := rand.New(rand.NewPCG(hash.Sum64(), 0)) //nolint:gosec // a made-up vector needs no secret
	vector := make([]float32, dimensions)
	var squares float64
	for i := range vector {
		vector[i] = float32(random.NormFloat64())
		squares += float64(vector[i]) * float64(vector[i])
	}
	for i := range vector {
		vector[i] /= float32(math.Sqrt(squares))
	}
	return vector
}

// Near is a vector that is this near to a text's. 1 is the same, and 0 is as far off as that of any other. Each name has
// another one.
func Near(text, name string, near float64) []float32 {
	vector, other := Vector(text), Vector(name)
	var squares float64
	for i := range vector {
		vector[i] = float32(near)*vector[i] + float32(1-near)*other[i]
		squares += float64(vector[i]) * float64(vector[i])
	}
	for i := range vector {
		vector[i] /= float32(math.Sqrt(squares))
	}
	return vector
}

func (m *Titan) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var asked struct {
		InputText  string `json:"inputText"`
		Dimensions int    `json:"dimensions"`
		Normalize  bool   `json:"normalize"`
	}
	body, err := io.ReadAll(r.Body)
	if err != nil { // whoever asked has given up, as embed.Texts does with the other texts when one is refused
		return
	}
	if err := json.Unmarshal(body, &asked, json.RejectUnknownMembers(true)); err != nil {
		m.t.Errorf("the stand-in for Titan can't read the request: %v", err)
	}
	if path, err := url.PathUnescape(r.URL.EscapedPath()); err != nil || path != "/model/"+Model+"/invoke" {
		m.t.Errorf("the stand-in for Titan was asked for %s", path)
	}
	if asked.Dimensions != dimensions || !asked.Normalize {
		m.t.Errorf("the stand-in for Titan was asked for %d dimensions, normalized: %v", asked.Dimensions, asked.Normalize)
	}
	m.mu.Lock()
	m.got = append(m.got, asked.InputText)
	m.now++
	m.most = max(m.most, m.now)
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.now--
	}()
	tokens := utf8.RuneCountInString(asked.InputText)
	code, message := "", "secret"
	if m.Refuse != nil {
		code = m.Refuse(asked.InputText)
	}
	switch {
	case code != "":
	case asked.InputText == "":
		code = "ValidationException"
	case tokens > maxLetters:
		code, message = "ValidationException", "Malformed input request: expected maxLength: 50000, please reformat your input and try again."
	case tokens > m.MaxTokens:
		code, message = "ValidationException", "400 Bad Request: Too many input tokens. Max input tokens: 8192, secret"
	}
	w.Header().Set("Content-Type", "application/json")
	if code != "" {
		refuse(w, code, message)
		return
	}
	_ = json.MarshalWrite(w, map[string]any{"embedding": Vector(asked.InputText), "inputTextTokenCount": tokens})
}

func refuse(w http.ResponseWriter, code, message string) {
	status := map[string]int{
		"AccessDeniedException": http.StatusForbidden, "ValidationException": http.StatusBadRequest,
		"ThrottlingException": http.StatusTooManyRequests,
	}[code]
	if status == 0 {
		status = http.StatusInternalServerError
	}
	w.Header().Set("X-Amzn-Errortype", code)
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, map[string]any{"message": strings.TrimSpace(message)})
}
