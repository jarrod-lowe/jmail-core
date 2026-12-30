package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/zalando/go-keyring"
)

const (
	madeUpClient = "madeupclient"
	newToken     = "made-up-new-refresh-token"
	oldToken     = "made-up-old-refresh-token"
	accessToken  = "made-up-access-token"
	madeUpCode   = "made-up-code"
	// Cognito gives a new refresh token each time one is used. These have a number after them.
	rotatedToken = "made-up-rotated-refresh-token-"
)

// world is everything outside the command: Cognito, core's API, AWS, a browser, and the computer's password store.
type world struct {
	t       *testing.T
	outside outside
	cognito *httptest.Server
	api     *httptest.Server
	store   *memory
	config  string // where the settings of programs are
	address string // where the command really listens, as port 8765 may be in use

	// What a test can change.
	browse       func(link string) // what the person does with the link
	grant        func(code string) (status int, body string)
	refuseRevoke bool
	revoking     func() // what happens meanwhile
	refreshing   func() // what happens once the old token is used up, and before the answer
	keepsToken   bool   // Cognito gives no new refresh token
	refuseToken  string // the error for any refresh token
	published    map[string]string
	accounts     string // what startup says of them
	answer       func(rw http.ResponseWriter, r *http.Request)
	screen       bool // the output is a terminal

	mu        sync.Mutex
	log       []string // what happened, in order
	asked     url.Values
	secrets   []string // what must never be shown
	awsCalls  int
	opened    int
	lastPage  string
	browsing  sync.WaitGroup
	challenge string
	works     string // the only refresh token that Cognito takes
	rotations int
	calls     []apiCall
}

// apiCall is what the API was sent.
type apiCall struct {
	header http.Header
	body   string
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, config: t.TempDir(), secrets: []string{newToken, oldToken, rotatedToken, accessToken, madeUpCode}}
	w.works = oldToken
	w.accounts = `[{"id":"madeup1"}]`
	w.answer = func(rw http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(rw, `{"ok":true}`) }
	w.store = &memory{world: w, saved: map[string]string{}}
	w.browse = func(link string) { w.visit(link) }
	w.grant = func(string) (int, string) {
		return http.StatusOK, `{"access_token":"` + accessToken + `","refresh_token":"` + newToken + `","token_type":"Bearer","expires_in":900}`
	}
	w.cognito = w.newCognito()
	w.api = w.newAPI()
	w.published = map[string]string{
		"/published/test/jmail-core/login/login-url":     w.cognito.URL,
		"/published/test/jmail-core/login/cli-client-id": madeUpClient,
		"/published/test/jmail-core/api/url":             w.api.URL,
	}
	w.outside = outside{
		passwords:  w.store,
		aws:        w.newAWS(),
		configDir:  func() (string, error) { return w.config, nil },
		transport:  w.cognito.Client().Transport, // it trusts the API's certificate too, which is the same
		listen:     w.listen,
		open:       w.open,
		loginLimit: 20 * time.Second,
		doneWait:   20 * time.Second,
		lockLimit:  20 * time.Second,
		stdin:      strings.NewReader(""),
		terminal:   func(io.Writer) bool { return w.screen },
	}
	return w
}

// happened adds to the log.
func (w *world) happened(what string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.log = append(w.log, what)
}

func (w *world) events() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.log)
}

// run runs the command, and checks that it shows no secret.
func (w *world) run(ctx context.Context, args ...string) (string, error) {
	w.t.Helper()
	var out strings.Builder
	err := run(ctx, args, &out, w.outside)
	w.browsing.Wait()
	shown := out.String()
	if err != nil {
		shown += explain(err) + err.Error()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, secret := range w.secrets {
		if strings.Contains(shown, secret) || strings.Contains(w.lastPage, secret) {
			w.t.Errorf("it shows the secret %q", secret)
		}
	}
	return out.String(), err
}

func (w *world) newCognito() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /oauth2/authorize", func(rw http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.mu.Lock()
		w.asked = q
		w.challenge = q.Get("code_challenge")
		w.mu.Unlock()
		http.Redirect(rw, r, q.Get("redirect_uri")+"?"+url.Values{"code": {madeUpCode}, "state": {q.Get("state")}}.Encode(), http.StatusFound)
	})
	mux.HandleFunc("POST /oauth2/token", func(rw http.ResponseWriter, r *http.Request) {
		if _, _, basic := r.BasicAuth(); basic || r.PostFormValue("client_secret") != "" {
			w.t.Error("it sends a client secret")
		}
		if r.PostFormValue("grant_type") == "refresh_token" {
			w.refresh(rw, r)
			return
		}
		w.happened("exchange")
		verifier := r.PostFormValue("code_verifier")
		w.mu.Lock()
		w.secrets = append(w.secrets, verifier)
		challenge := w.challenge
		w.mu.Unlock()
		sum := sha256.Sum256([]byte(verifier))
		if challenge != "" && base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			w.t.Error("the verifier doesn't match the challenge")
		}
		for name, want := range map[string]string{"client_id": madeUpClient, "grant_type": "authorization_code", "redirect_uri": "http://localhost:8765/callback"} {
			if got := r.PostFormValue(name); got != want {
				w.t.Errorf("%s is %q", name, got)
			}
		}
		status, body := w.grant(r.PostFormValue("code"))
		rw.Header().Set("Content-Type", "application/json")
		if status == http.StatusFound {
			rw.Header().Set("Location", "/elsewhere")
		}
		rw.WriteHeader(status)
		_, _ = io.WriteString(rw, body)
	})
	mux.HandleFunc("POST /oauth2/revoke", func(rw http.ResponseWriter, r *http.Request) {
		w.happened("revoke " + r.PostFormValue("token") + " of " + r.PostFormValue("client_id"))
		if w.revoking != nil {
			w.revoking()
		}
		if w.refuseRevoke {
			rw.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(rw, `{"error":"invalid_request","error_description":"`+r.PostFormValue("token")+`"}`)
		}
	})
	mux.HandleFunc("GET /logout", func(rw http.ResponseWriter, r *http.Request) {
		w.happened("browser logout")
		if got := r.URL.RawQuery; got != "client_id="+madeUpClient+"&logout_uri=http%3A%2F%2Flocalhost%3A8765%2Fdone" {
			w.t.Errorf("the logout asks for %q", got)
		}
		http.Redirect(rw, r, r.URL.Query().Get("logout_uri"), http.StatusFound)
	})
	mux.HandleFunc("/elsewhere", func(http.ResponseWriter, *http.Request) { w.t.Error("it followed a redirect") })
	server := httptest.NewTLSServer(mux)
	w.t.Cleanup(server.Close)
	return server
}

// refresh gives an access token for a refresh token, which can't be used again. The real Cognito takes the old one for
// another minute, but then a mistake wouldn't show here.
func (w *world) refresh(rw http.ResponseWriter, r *http.Request) {
	token := r.PostFormValue("refresh_token")
	w.happened("refresh " + token + " of " + r.PostFormValue("client_id"))
	rw.Header().Set("Content-Type", "application/json")
	w.mu.Lock()
	refused := w.refuseToken
	if refused == "" && token != w.works {
		refused = "invalid_grant"
	}
	if refused != "" {
		w.mu.Unlock()
		rw.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(rw, `{"error":%q,"error_description":%q}`, refused, token)
		return
	}
	w.rotations++
	answer := map[string]any{"access_token": fmt.Sprint(accessToken, "-", w.rotations), "token_type": "Bearer", "expires_in": 900}
	if !w.keepsToken {
		w.works = fmt.Sprint(rotatedToken, w.rotations)
		answer["refresh_token"] = w.works
	}
	w.mu.Unlock()
	if w.refreshing != nil {
		w.refreshing()
	}
	_ = json.NewEncoder(rw).Encode(answer)
}

// newAPI stands in for core's API. It takes any access token that Cognito gave.
func (w *world) newAPI() *httptest.Server {
	server := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.t.Error(err)
		}
		w.happened(r.Method + " " + r.RequestURI)
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "+accessToken+"-") {
			w.t.Error("the API got no access token")
		}
		w.mu.Lock()
		w.calls = append(w.calls, apiCall{r.Header, string(body)})
		w.mu.Unlock()
		if r.URL.Path == "/elsewhere" {
			w.t.Error("it followed a redirect")
		}
		if r.RequestURI == "/v1/startup" && w.accounts != "" {
			_, _ = io.WriteString(rw, `{"accounts":`+w.accounts+`,"types":[]}`)
			return
		}
		w.answer(rw, r)
	}))
	w.t.Cleanup(server.Close)
	return server
}

// answers makes the API give this answer to everything, startup included.
func (w *world) answers(status int, body string) {
	w.accounts = ""
	w.answer = func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(status)
		_, _ = io.WriteString(rw, body)
	}
}

// lastCall is what the API was sent last.
func (w *world) lastCall() apiCall {
	w.t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.calls) == 0 {
		w.t.Fatal("the API wasn't called")
	}
	return w.calls[len(w.calls)-1]
}

// locked says whether a command holds the lock of test now.
func (w *world) locked() bool {
	o := w.outside
	o.lockLimit = time.Millisecond
	unlock, err := o.lock(context.Background(), "test")
	if err == nil {
		unlock()
	}
	return err != nil
}

// newAWS stands in for SSM.
func (w *world) newAWS() func(context.Context) (aws.Config, error) {
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.awsCalls++
		w.mu.Unlock()
		if got := r.Header.Get("X-Amz-Target"); got != "AmazonSSM.GetParameters" {
			w.t.Errorf("it asks AWS for %q", got)
		}
		var input struct{ Names []string }
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			w.t.Error(err)
		}
		rw.Header().Set("Content-Type", "application/x-amz-json-1.1")
		if w.published == nil {
			rw.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(rw, `{"__type":"AccessDeniedException","message":"someone may not do that"}`)
			return
		}
		type parameter struct{ Name, Value string }
		answer := struct {
			Parameters        []parameter
			InvalidParameters []string
		}{}
		for _, name := range input.Names {
			if value, ok := w.published[name]; ok {
				answer.Parameters = append(answer.Parameters, parameter{name, value})
			} else {
				answer.InvalidParameters = append(answer.InvalidParameters, name)
			}
		}
		_ = json.NewEncoder(rw).Encode(answer)
	}))
	w.t.Cleanup(server.Close)
	return func(context.Context) (aws.Config, error) {
		return aws.Config{
			Region:       "ap-southeast-2",
			BaseEndpoint: &server.URL,
			Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{AccessKeyID: "made-up", SecretAccessKey: "made-up"}, nil
			}),
			RetryMaxAttempts: 1,
		}, nil
	}
}

func (w *world) listen() ([]net.Listener, error) {
	l, err := (&net.ListenConfig{}).Listen(w.t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	w.address = l.Addr().String()
	return []net.Listener{l}, nil
}

func (w *world) open(link string) error {
	w.mu.Lock()
	w.opened++
	w.mu.Unlock()
	w.browsing.Go(func() { w.browse(link) })
	return nil
}

// browser is one that finds the command at localhost:8765, wherever it really listens.
func (w *world) browser() *http.Client {
	transport := w.cognito.Client().Transport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == "localhost:8765" {
			address = w.address
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	return &http.Client{Transport: transport, Timeout: 20 * time.Second}
}

// visit opens a page and what it leads to, and gives the status of the last one.
func (w *world) visit(link string) int {
	return w.get(w.browser(), link)
}

// visitOnly opens a page, and doesn't go where it leads.
func (w *world) visitOnly(link string) int {
	browser := w.browser()
	browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return w.get(browser, link)
}

func (w *world) get(browser *http.Client, link string) int {
	request, err := http.NewRequestWithContext(w.t.Context(), http.MethodGet, link, nil)
	if err != nil {
		w.t.Error(err)
		return 0
	}
	response, err := browser.Do(request)
	if err != nil {
		w.t.Errorf("the browser failed: %v", err)
		return 0
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		w.t.Error(err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lastPage = string(body)
	return response.StatusCode
}

// callback is the address that Cognito sends the browser to, with the state of the link.
func callback(link string, more url.Values) string {
	parsed, err := url.Parse(link)
	if err != nil {
		return err.Error()
	}
	more.Set("state", parsed.Query().Get("state"))
	return "http://localhost:8765/callback?" + more.Encode()
}

// file is where the addresses of test are saved.
func (w *world) file() string { return filepath.Join(w.config, "jmail", "test.json") }

// saveAddresses writes the file as the first version did, with no address of the API.
func (w *world) saveAddresses(loginURL, client string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(w.file()), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(w.file(), fmt.Appendf(nil, `{"loginUrl":%q,"cliClientId":%q}`, loginURL, client), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) savedAddresses() string {
	w.t.Helper()
	content, err := os.ReadFile(w.file())
	if err != nil {
		w.t.Fatal(err)
	}
	return string(content)
}

// memory is a password store that forgets. It logs what happens to the login, and not the check that it works.
type memory struct {
	mu     sync.Mutex
	world  *world
	saved  map[string]string
	broken error  // for everything
	full   error  // for saving a login
	stuck  error  // for changing a login that was just saved
	unread string // a login that it takes, but can't give back
}

func (m *memory) Get(service, user string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken != nil {
		return "", m.broken
	}
	value, ok := m.saved[service+"/"+user]
	if !ok {
		return "", keyring.ErrNotFound
	}
	if value == m.unread {
		return "", errMadeUp
	}
	return value, nil
}

func (m *memory) Set(service, user, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken != nil {
		return m.broken
	}
	if service == "jmail" {
		if m.full != nil {
			return m.full
		}
		m.world.happened("save " + value)
		if m.stuck != nil {
			m.full = m.stuck
		}
	}
	m.saved[service+"/"+user] = value
	return nil
}

func (m *memory) Delete(service, user string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken != nil {
		return m.broken
	}
	if service == "jmail" {
		m.world.happened("delete")
	}
	delete(m.saved, service+"/"+user)
	return nil
}

// only checks that the store holds this login and nothing else. With "", it holds nothing.
func (m *memory) only(t *testing.T, token string) {
	t.Helper()
	if token == "" && len(m.saved) == 0 {
		return
	}
	if len(m.saved) != 1 || m.saved["jmail/test"] != token {
		t.Errorf("the password store holds %v", m.saved)
	}
}

var errMadeUp = errors.New("made-up failure")

func contains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("it doesn't say %q: %s", part, text)
		}
	}
}

func failsWith(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("there is no error")
	}
	contains(t, explain(err), parts...)
}
