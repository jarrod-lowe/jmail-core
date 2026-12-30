package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// newCallWorld is one where the person is logged in, and the addresses are saved.
func newCallWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.store.saved["jmail/test"] = oldToken
	if err := writeAddresses(w.file(), addresses{LoginURL: w.cognito.URL, ClientID: madeUpClient, APIURL: w.api.URL}); err != nil {
		t.Fatal(err)
	}
	return w
}

// The first two things that happen in each call. The new token is saved before anything else is asked.
var renewed = []string{"refresh " + oldToken + " of " + madeUpClient, "save " + rotatedToken + "1"}

func (w *world) onlyHappened(more ...string) {
	w.t.Helper()
	if got, want := w.events(), slices.Concat(renewed, more); !slices.Equal(got, want) {
		w.t.Errorf("what happened is %q, not %q", got, want)
	}
}

func TestCallPaths(t *testing.T) {
	short := "/v1/accounts/madeup1"
	for path, want := range map[string][]string{
		"/v1/startup":                {"/v1/startup"},
		"/v1/words?lang=mi":          {"/v1/words?lang=mi"},
		"/sys/v1/types/a%2Fb":        {"/sys/v1/types/a%2Fb"},
		"/threads?list=inbox":        {"/v1/startup", short + "/threads?list=inbox"},
		"/threads?a=%2e%2e/../&b=?+": {"/v1/startup", short + "/threads?a=%2e%2e/../&b=?+"},
		"/v1x":                       {"/v1/startup", short + "/v1x"},
		"/threads/a..b":              {"/v1/startup", short + "/threads/a..b"},
	} {
		t.Run(path, func(t *testing.T) {
			w := newCallWorld(t)
			out, err := w.run(t.Context(), "call", "get", path)
			if err != nil {
				t.Fatal(err)
			}
			if path != "/v1/startup" && out != `{"ok":true}` {
				t.Errorf("it prints %q", out)
			}
			for i := range want {
				want[i] = "GET " + want[i]
			}
			w.onlyHappened(want...)
			if _, sent := w.lastCall().header["Content-Type"]; sent {
				t.Error("it says what the body is, and there is none")
			}
			if _, sent := w.lastCall().header["Idempotency-Key"]; sent {
				t.Error("a GET has a key")
			}
			w.store.only(t, rotatedToken+"1")
			if w.awsCalls != 0 {
				t.Error("it asked AWS")
			}
		})
	}
}

// All of these are refused before anything is asked, or even read from the password store.
func TestCallWrongInput(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		says string
	}{
		"nothing":                 {nil, "usage"},
		"no path":                 {[]string{"GET"}, "usage"},
		"a third word":            {[]string{"GET", "/v1/startup", "more"}, "usage"},
		"an unknown option":       {[]string{"GET", "/v1/startup", "-other"}, "-other"},
		"an environment":          {[]string{"GET", "/v1/startup", "-env", "../test"}, "-env"},
		"a method with a space":   {[]string{"GET /", "/v1/startup"}, "method"},
		"an empty method":         {[]string{"", "/v1/startup"}, "method"},
		"no slash":                {[]string{"GET", "threads?private"}, "start with one /"},
		"an empty path":           {[]string{"GET", ""}, "start with one /"},
		"a web address":           {[]string{"GET", "https://madeup.example/private"}, "start with one /"},
		"another host":            {[]string{"GET", "//madeup.example/private"}, "start with one /"},
		"a fragment":              {[]string{"GET", "/threads?private#there"}, "#"},
		"a newline":               {[]string{"GET", "/threads?private\nHost: madeup.example"}, "percent"},
		"a space":                 {[]string{"GET", "/threads?q=private mail"}, "percent"},
		"other letters":           {[]string{"GET", "/threads?q=private\u202e"}, "percent"},
		"a backslash":             {[]string{"GET", `/threads\private`}, "percent"},
		"a coded newline":         {[]string{"GET", "/threads/%0aprivate"}, "path"},
		"a bad code":              {[]string{"GET", "/threads/%zzprivate"}, "path"},
		"up":                      {[]string{"GET", "/threads/../../private"}, "`..`"},
		"up at the end":           {[]string{"GET", "/v1/accounts/private/.."}, "`..`"},
		"up in code":              {[]string{"GET", "/v1/%2e%2E/private"}, "`..`"},
		"up with coded slashes":   {[]string{"GET", "/v1/x%2f..%2fprivate"}, "`..`"},
		"up with coded backslash": {[]string{"GET", "/v1/x%5c..%5cprivate"}, "path"},
		"here":                    {[]string{"GET", "/./private"}, "`..`"},
		"an account's form":       {[]string{"GET", "/threads", "-account", "../private"}, "-account"},
		"an empty account":        {[]string{"GET", "/threads", "-account", ""}, "-account"},
		"an account for /v1/":     {[]string{"GET", "/v1/startup", "-account", "madeup1"}, "-account"},
		"an account for /sys/":    {[]string{"GET", "/sys/v1/x", "-account", "madeup1"}, "-account"},
		"a key for GET":           {[]string{"GET", "/v1/startup", "-idempotency-key", "a"}, "-idempotency-key"},
		"an empty key":            {[]string{"POST", "/v1/x", "-idempotency-key", ""}, "-idempotency-key"},
		"a key with a newline":    {[]string{"POST", "/v1/x", "-idempotency-key", "a\nb"}, "-idempotency-key"},
		"a body that isn't JSON":  {[]string{"POST", "/v1/x", "-body", `{"private":`}, "JSON"},
		"an empty body":           {[]string{"POST", "/v1/x", "-body", ""}, "JSON"},
		"nothing in stdin":        {[]string{"POST", "/v1/x", "-body", "@-"}, "JSON"},
		"no such file":            {[]string{"POST", "/v1/x", "-body", "@/no/such/file"}, "/no/such/file"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCallWorld(t)
			w.store.broken = errMadeUp
			out, err := w.run(t.Context(), append([]string{"call"}, tc.args...)...)
			failsWith(t, err, tc.says)
			if out != "" || len(w.events()) != 0 || strings.Contains(err.Error(), "made-up failure") {
				t.Errorf("it went on: %q, %v, %q", out, err, w.events())
			}
			if strings.Contains(err.Error(), "private") {
				t.Errorf("it repeats what may be private: %v", err)
			}
		})
	}
}

func TestCallOptionsInAnyPlace(t *testing.T) {
	for _, line := range []string{
		"-env test -account madeup2 -body {} -idempotency-key k POST /x",
		"POST -env test -account madeup2 -body {} -idempotency-key k /x",
		"POST /x -env test -account madeup2 -body {} -idempotency-key k",
		"-env=test POST --account madeup2 /x -body {} -idempotency-key=k",
	} {
		t.Run(line, func(t *testing.T) {
			w := newCallWorld(t)
			if _, err := w.run(t.Context(), append([]string{"call"}, strings.Fields(line)...)...); err != nil {
				t.Fatal(err)
			}
			w.onlyHappened("POST /v1/accounts/madeup2/x")
			if got := w.lastCall(); got.body != "{}" || got.header.Get("Idempotency-Key") != "k" {
				t.Errorf("the API got %v", got)
			}
		})
	}
	w := newCallWorld(t)
	_, err := w.run(t.Context(), "call", "GET", "/v1/startup", "-env", "prod")
	failsWith(t, err, "aren't logged in to prod", "jmail login -env prod")
}

func TestCallHelp(t *testing.T) {
	out, err := newWorld(t).run(t.Context(), "call", "GET", "-h")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, out, "usage", "jmail call")
}

func TestCallAccounts(t *testing.T) {
	for name, tc := range map[string]struct {
		accounts string
		says     []string
	}{
		"none":            {`[]`, []string{"no account"}},
		"several":         {`[{"id":"madeup1","name":"Home\u001b[2J\u202e"},{"id":"madeup2"}]`, []string{"-account", "madeup1  Home[2J", "madeup2"}},
		"a bad ID":        {`[{"id":"../../sys"}]`, []string{"account ID"}},
		"another form":    {`"madeup1"`, []string{"startup", "can't be read"}},
		"a bad ID of two": {`[{"id":"a\u001b[2J"},{"id":"madeup2"}]`, []string{"-account", "madeup2"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCallWorld(t)
			w.accounts = tc.accounts
			out, err := w.run(t.Context(), "call", "GET", "/threads")
			failsWith(t, err, tc.says...)
			if out != "" || strings.ContainsAny(err.Error(), "\x1b\u202e") {
				t.Errorf("it prints %q and %q", out, err)
			}
			w.onlyHappened("GET /v1/startup")
		})
	}
}

// The reply is startup's and not the one that was asked for, so it isn't printed.
func TestCallCannotFindTheAccount(t *testing.T) {
	w := newCallWorld(t)
	w.answers(http.StatusForbidden, `{"error":{"kind":"forbidden"}}`)
	out, err := w.run(t.Context(), "call", "POST", "/threads:modify", "-body", "{}")
	failsWith(t, err, "your account", "403 Forbidden", "no account yet")
	if out != "" || strings.Contains(err.Error(), "-idempotency-key") {
		t.Errorf("it prints %q and %v", out, err)
	}
	w.onlyHappened("GET /v1/startup")
}

func TestCallBody(t *testing.T) {
	body := "{ \"a\": 1.0 }\n"
	file := filepath.Join(t.TempDir(), "change.json")
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, option := range map[string]string{"text": body, "file": "@" + file, "stdin": "@-"} {
		t.Run(name, func(t *testing.T) {
			w := newCallWorld(t)
			w.outside.stdin = strings.NewReader(body)
			if _, err := w.run(t.Context(), "call", "PATCH", "/v1/x", "-body", option); err != nil {
				t.Fatal(err)
			}
			got := w.lastCall()
			if got.body != body || got.header.Get("Content-Type") != "application/json" {
				t.Errorf("the API got %v", got)
			}
			w.onlyHappened("PATCH /v1/x")
		})
	}
}

func TestEachPostHasItsOwnKey(t *testing.T) {
	w := newCallWorld(t)
	for range 2 {
		if _, err := w.run(t.Context(), "call", "post", "/v1/x"); err != nil {
			t.Fatal(err)
		}
	}
	first, second := w.calls[0].header.Get("Idempotency-Key"), w.calls[1].header.Get("Idempotency-Key")
	if len(first) < 26 || first == second {
		t.Errorf("the keys are %q and %q", first, second)
	}
}

// A change may have been made even if the answer doesn't say so. So the person gets the key, to repeat it with.
func TestHowToRepeat(t *testing.T) {
	cut := func(rw http.ResponseWriter, _ *http.Request) {
		connection, _, err := http.NewResponseController(rw).Hijack()
		if err == nil {
			_ = connection.Close()
		}
	}
	half := func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(rw, `{"half":`)
		_ = http.NewResponseController(rw).Flush()
		cut(rw, r)
	}
	status := func(status int) http.HandlerFunc {
		return func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(status) }
	}
	for name, tc := range map[string]struct {
		method string
		answer http.HandlerFunc
		says   string
		hint   bool
	}{
		"no answer":       {"POST", cut, "the API couldn't be reached", true},
		"half an answer":  {"POST", half, "the API's answer can't be read", true},
		"a server error":  {"POST", status(502), "the API answered 502 Bad Gateway", true},
		"refused":         {"POST", status(409), "the API answered 409 Conflict", false},
		"not a POST":      {"PATCH", cut, "the API couldn't be reached", false},
		"not a POST, 502": {"PATCH", status(502), "502", false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCallWorld(t)
			w.answer = tc.answer
			_, err := w.run(t.Context(), "call", tc.method, "/x?private", "-account", "madeup1")
			failsWith(t, err, tc.says)
			key := w.lastCall().header.Get("Idempotency-Key")
			if hint := key != "" && strings.Contains(err.Error(), "-idempotency-key "+key); hint != tc.hint {
				t.Errorf("it says %v", err)
			}
			if strings.Contains(err.Error(), "private") {
				t.Errorf("it shows the query: %v", err)
			}
		})
	}
}

// slow fails as a client does that has waited too long for this host.
type slow struct {
	http.RoundTripper
	host string
}

func (s slow) RoundTrip(r *http.Request) (*http.Response, error) {
	if "https://"+r.URL.Host == s.host {
		return nil, context.DeadlineExceeded
	}
	return s.RoundTripper.RoundTrip(r)
}

func TestCallTakesTooLong(t *testing.T) {
	w := newCallWorld(t)
	w.outside.transport = slow{w.outside.transport, w.api.URL}
	_, err := w.run(t.Context(), "call", "GET", "/v1/x?private")
	failsWith(t, err, "the API took too long to answer")
	w = newCallWorld(t)
	w.outside.transport = slow{w.outside.transport, w.cognito.URL}
	_, err = w.run(t.Context(), "call", "GET", "/v1/x?private")
	failsWith(t, err, "Cognito took too long to answer")
	w.store.only(t, oldToken)
}

func TestCallErrorReplies(t *testing.T) {
	for status, says := range map[int]string{
		http.StatusBadRequest:   "the API answered 400 Bad Request",
		http.StatusUnauthorized: "the API answered 401 Unauthorized: it didn't accept the login",
		http.StatusForbidden:    "the API answered 403 Forbidden: you may have no account yet",
		http.StatusTeapot + 181: "the API answered 599",
	} {
		w := newCallWorld(t)
		w.answers(status, `{"error":{}}`)
		out, err := w.run(t.Context(), "call", "GET", "/v1/x")
		failsWith(t, err, says)
		if out != `{"error":{}}` {
			t.Errorf("it prints %q", out)
		}
	}
}

func TestCallFollowsNoRedirect(t *testing.T) {
	w := newCallWorld(t)
	w.answer = func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, "/elsewhere", http.StatusFound) }
	_, err := w.run(t.Context(), "call", "DELETE", "/v1/x")
	failsWith(t, err, "302 Found")
	w.onlyHappened("DELETE /v1/x")
}

func TestCallWithNoLogin(t *testing.T) {
	w := newWorld(t)
	_, err := w.run(t.Context(), "call", "GET", "/v1/startup")
	failsWith(t, err, "aren't logged in to test", "jmail login")
	if w.awsCalls != 0 || len(w.events()) != 0 {
		t.Error("it asked for something")
	}
}

func TestTheLoginIsNotRenewed(t *testing.T) {
	for refused, says := range map[string]string{
		"invalid_grant":  "your login to test has ended: run `jmail login -env test`",
		"invalid_client": "Cognito answered invalid_client",
	} {
		w := newCallWorld(t)
		w.refuseToken = refused
		_, err := w.run(t.Context(), "call", "GET", "/v1/startup")
		failsWith(t, err, says)
		if len(w.events()) != 1 {
			t.Errorf("what happened is %q", w.events())
		}
		w.store.only(t, oldToken)
	}
}

func TestCognitoMayKeepTheToken(t *testing.T) {
	w := newCallWorld(t)
	w.keepsToken = true
	if _, err := w.run(t.Context(), "call", "GET", "/v1/startup"); err != nil {
		t.Fatal(err)
	}
	if got, want := w.events(), []string{renewed[0], "GET /v1/startup"}; !slices.Equal(got, want) {
		t.Errorf("what happened is %q", got)
	}
	w.store.only(t, oldToken)
}

// fullDisk takes nothing.
type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errMadeUp }

// The API did it, but the person never saw the reply. Only the same key can get it again.
func TestTheReplyCannotBeWritten(t *testing.T) {
	w := newCallWorld(t)
	err := run(t.Context(), []string{"call", "POST", "/v1/things"}, fullDisk{}, w.outside)
	failsWith(t, err, errMadeUp.Error(), "-idempotency-key ")
}

func TestTheNewTokenCannotBeSaved(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil func(*memory)
		left  string
	}{
		"not taken": {func(m *memory) { m.full = errMadeUp }, oldToken},
		// The store has it, perhaps. The old one is no use any more, so it must not take its place.
		"not given back": {func(m *memory) { m.unread = rotatedToken + "1" }, rotatedToken + "1"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCallWorld(t)
			tc.spoil(w.store)
			out, err := w.run(t.Context(), "call", "GET", "/v1/startup")
			failsWith(t, err, "couldn't be saved", "didn't take it", "run `jmail login -env test`")
			if out != "" || len(w.calls) != 0 {
				t.Error("it called the API")
			}
			if !slices.Contains(w.events(), "revoke "+rotatedToken+"1 of "+madeUpClient) {
				t.Errorf("Cognito still has a login that nobody can end: %q", w.events())
			}
			w.store.only(t, tc.left)
		})
	}
}

// Stopping between Cognito's answer and the saving would lose the login.
func TestStoppedWhileTheLoginIsRenewed(t *testing.T) {
	w := newCallWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	w.refreshing = cancel
	_, err := w.run(ctx, "call", "GET", "/v1/startup")
	failsWith(t, err, "stopped")
	w.onlyHappened()
	w.store.only(t, rotatedToken+"1")
}

func TestStoppedWhileTheAPIIsAsked(t *testing.T) {
	w := newCallWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	w.answer = func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
		panic(http.ErrAbortHandler) // to send no answer, as one could still arrive while the client closes the connection
	}
	_, err := w.run(ctx, "call", "POST", "/v1/x")
	failsWith(t, err, "stopped", "-idempotency-key "+w.lastCall().header.Get("Idempotency-Key"))
}

func TestTwoCallsAtOnce(t *testing.T) {
	w := newCallWorld(t)
	w.refreshing = func() { time.Sleep(50 * time.Millisecond) } // the other one gets as far as it can
	var both sync.WaitGroup
	for range 2 {
		both.Go(func() {
			if out, err := w.run(t.Context(), "call", "GET", "/threads"); err != nil || out != `{"ok":true}` {
				t.Errorf("one gives %q, %v", out, err)
			}
		})
	}
	both.Wait()
	w.store.only(t, w.works)
	if w.rotations != 2 {
		t.Errorf("Cognito gave %d tokens", w.rotations)
	}
}

// The API may take half a minute, so other commands must not wait for it.
func TestCallHoldsTheLockOnlyForTheLogin(t *testing.T) {
	w := newCallWorld(t)
	w.refreshing = func() {
		if !w.locked() {
			t.Error("another command can use the same token")
		}
	}
	w.answer = func(http.ResponseWriter, *http.Request) {
		if w.locked() {
			t.Error("it holds the lock while the API works")
		}
	}
	if _, err := w.run(t.Context(), "call", "GET", "/v1/x"); err != nil {
		t.Fatal(err)
	}
}

// The first version saved no address of the API. AWS is asked for it once.
func TestCallWithAddressesOfTheFirstVersion(t *testing.T) {
	w := newCallWorld(t)
	w.saveAddresses(w.cognito.URL, madeUpClient)
	for range 2 {
		if _, err := w.run(t.Context(), "call", "GET", "/v1/startup"); err != nil {
			t.Fatal(err)
		}
	}
	if w.awsCalls != 1 {
		t.Errorf("AWS was asked %d times", w.awsCalls)
	}
	contains(t, w.savedAddresses(), w.api.URL, w.cognito.URL)
}

// The saved login belongs to the old addresses, so logging out needs them.
func TestCallWhenTheLoginAddressesChanged(t *testing.T) {
	w := newCallWorld(t)
	w.saveAddresses(w.cognito.URL, "oldclient")
	_, err := w.run(t.Context(), "call", "GET", "/v1/startup")
	failsWith(t, err, "changed", "jmail login -env test -refresh-addresses")
	contains(t, w.savedAddresses(), "oldclient")
	if strings.Contains(w.savedAddresses(), w.api.URL) || len(w.events()) != 0 {
		t.Error("it went on")
	}
	w.store.only(t, oldToken)
}

func TestCallWhenAWSRefuses(t *testing.T) {
	w := newCallWorld(t)
	w.saveAddresses(w.cognito.URL, madeUpClient)
	w.published = nil
	_, err := w.run(t.Context(), "call", "GET", "/v1/startup")
	failsWith(t, err, "AccessDeniedException", "AWS_PROFILE")
	w.store.only(t, oldToken)
}

func TestLoginThenCall(t *testing.T) {
	w := newWorld(t)
	w.works = newToken
	for _, args := range [][]string{{"login"}, {"call", "GET", "/v1/startup"}, {"call", "GET", "/v1/startup"}, {"logout"}} {
		if _, err := w.run(t.Context(), args...); err != nil {
			t.Fatal(args, err)
		}
	}
	if !slices.Contains(w.events(), "revoke "+rotatedToken+"2 of "+madeUpClient) {
		t.Errorf("what happened is %q", w.events())
	}
	w.store.only(t, "")
	if w.awsCalls != 1 {
		t.Errorf("AWS was asked %d times", w.awsCalls)
	}
}
