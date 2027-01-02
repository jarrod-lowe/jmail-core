package apitest_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/typekit"
	"github.com/jarrod-lowe/jmail-core/typekit/fakecore"
)

// between starts a server in front of the fake core, which checks what goes through it. If either side of typekit
// drifts from the API's document, a test that uses it fails.
func between(t *testing.T, core *fakecore.Core) string {
	t.Helper()
	behind, err := url.Parse(core.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(behind)
			r.Out.Host = r.In.Host // which is signed
		},
		ModifyResponse: func(reply *http.Response) error {
			operation := map[string]string{
				"manifest": "putManifest", "addresses:resolve": "resolveAddresses", "messages:prepare": "prepareMessage",
				"messages:commit": "commitMessage",
			}[path.Base(reply.Request.URL.Path)]
			if operation == "" {
				return nil // an upload
			}
			body, err := io.ReadAll(reply.Body)
			if err != nil {
				return err
			}
			reply.Body = io.NopCloser(bytes.NewReader(body))
			apitest.Check(t, operation, apitest.Reply{
				Status: reply.StatusCode, ContentType: reply.Header.Get("Content-Type"), Body: string(body),
			})
			return nil
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/sys/") {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			for _, problem := range apitest.Request(t, r) {
				t.Errorf("typekit's request to %s is not what api/openapi.yaml says: %s", path.Base(r.URL.Path), problem)
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestTypekitAndItsFakeCoreFitTheDocument(t *testing.T) {
	core := fakecore.New(t)
	owned := contract.Address{Kind: "sample", Value: "someone@sample.example"}
	core.Claim("account1", owned)
	client, err := typekit.New(between(t, core), "sample", core.Config())
	if err != nil {
		t.Fatal(err)
	}
	registerAndChange(t, client)
	for _, address := range []contract.Address{owned, {Kind: "sample", Value: "nobody@sample.example"}} {
		if _, _, err := client.Resolve(t.Context(), []contract.Address{address}); err != nil {
			t.Error(err)
		}
	}
	m := typekit.Message{
		Envelope: contract.Envelope{
			DedupeKey: "a", DeliveryID: "d1", Direction: contract.DirectionIn, SortAt: time.Now(),
			SenderVerified: contract.VerifiedYes, SenderKind: contract.SenderPerson, Title: "Made up", Preview: "Made up",
			Participants: []contract.Participant{{
				Role: contract.RoleFrom, Address: owned, Name: "Someone", Domains: []string{"sample.example"},
			}},
			DeliveredTo: []string{owned.Value},
			Threading: contract.Threading{
				Own: "a", Joins: []string{"b"}, Weak: &contract.Weak{Key: "c", Search: true, WithinDays: 3, SharedParticipant: true},
			},
			About:     &contract.About{Key: "a", Name: "b", State: contract.StateGood, Says: "c", Link: "https://sample.example"},
			Variables: map[string]any{"suspect": false, "size": 1.5, "list": "a"},
			Hints:     contract.Hints{Lossy: true, Truncated: true, Canary: "a"},
		},
		Content: contract.Content{Text: contract.Text{Body: "Made up", Full: "Made up"}},
		Files: []typekit.File{
			{ID: "raw", Role: contract.FileRaw, Name: "a.txt", MediaType: "text/plain", Charset: "utf-8", Data: []byte("a")},
			{ID: "empty", Role: contract.FileAttachment},
		},
	}
	for range 2 { // the second time core has it already
		if _, err := client.Store(t.Context(), "account1", m); err != nil {
			t.Fatal(err)
		}
	}
	m.Envelope.DedupeKey = "b"
	core.Fail(typekit.CallCommit, http.StatusInternalServerError, http.StatusConflict)
	if _, err := client.Store(t.Context(), "account1", m); err != nil {
		t.Error(err)
	}
	if _, err := client.Store(t.Context(), "account0", m); err == nil {
		t.Error("it stored a message for no account")
	}
}

// registerAndChange registers the client's type, and has a changed audience refused.
func registerAndChange(t *testing.T, client *typekit.Client) {
	t.Helper()
	if _, err := client.Store(t.Context(), "account1", typekit.Message{Envelope: contract.Envelope{
		DedupeKey: "a", DeliveryID: "d1", Direction: contract.DirectionIn, SortAt: time.Now(), SenderVerified: contract.VerifiedNo,
	}}); err == nil {
		t.Error("it stored a message of a type that isn't registered")
	}
	m := madeuptype.Manifest("sample")
	m.Compose = nil // a private type can't send
	for _, name := range []string{contract.PhraseCreate, contract.PhraseFinish, contract.PhraseAddressKind("madeup")} {
		delete(m.Words["en"], name)
	}
	m.Audience = contract.AudienceAccount
	if err := client.Register(t.Context(), m); err != nil {
		t.Error(err)
	}
	m.Audience = contract.AudienceParticipants
	if err := client.Register(t.Context(), m); err == nil {
		t.Error("it took another audience")
	}
}

// The fake core refuses the same requests as the document does.
func TestTheFakeCoreRefusesWhatTheDocumentDoes(t *testing.T) {
	core := fakecore.New(t)
	core.AddAccount("account1")
	registrar, err := typekit.New(core.URL, "sample", core.Config())
	if err != nil {
		t.Fatal(err)
	}
	if err := registrar.Register(t.Context(), madeuptype.Manifest("sample")); err != nil {
		t.Fatal(err)
	}
	send := func(t *testing.T, change func(*typekit.File)) error {
		t.Helper()
		var problems []string
		front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "messages:prepare") {
				problems = append(problems, apitest.Request(t, r)...)
			}
			w.WriteHeader(http.StatusForbidden)
		}))
		defer front.Close()
		m := typekit.Message{
			Envelope: contract.Envelope{
				DedupeKey: "a", DeliveryID: "d1", Direction: contract.DirectionIn, SortAt: time.Now(), SenderVerified: contract.VerifiedNo,
			},
			Files: []typekit.File{{ID: "raw", Role: contract.FileRaw, MediaType: "text/plain"}},
		}
		change(&m.Files[0])
		var err error
		for _, address := range []string{front.URL, core.URL} {
			client, newErr := typekit.New(address, "sample", core.Config())
			if newErr != nil {
				t.Fatal(newErr)
			}
			_, err = client.Store(t.Context(), "account1", m)
		}
		if refused := err != nil; refused != (len(problems) > 0) {
			t.Errorf("the fake core's error is %v, and the document's problems are %v", err, problems)
		}
		return err
	}
	for name, tc := range map[string]struct {
		change func(*typekit.File)
		ok     bool
	}{
		"good":                         {func(*typekit.File) {}, true},
		"a media type with parameters": {func(f *typekit.File) { f.MediaType = "text/plain; charset=utf-8" }, false},
		"half a media type":            {func(f *typekit.File) { f.MediaType = "text" }, false},
		"a long media type":            {func(f *typekit.File) { f.MediaType = "text/" + strings.Repeat("a", 130) }, false},
		"a wrong charset":              {func(f *typekit.File) { f.Charset = "utf 8" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := send(t, tc.change)
			if (err == nil) != tc.ok || !tc.ok && !typekit.Hopeless(err) {
				t.Errorf("the error is %v", err)
			}
		})
	}
}
