package main

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func TestLogin(t *testing.T) {
	w := newWorld(t)
	out, err := w.run(t.Context(), "login")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, out, "You're logged in to test, for 30 days", w.cognito.URL+"/oauth2/authorize?", "if the browser doesn't open")
	contains(t, w.lastPage, "You're logged in")
	for name, want := range map[string]string{
		"response_type":         "code",
		"client_id":             madeUpClient,
		"redirect_uri":          "http://localhost:8765/callback",
		"scope":                 "jmail-core/api",
		"code_challenge_method": "S256",
	} {
		if got := w.asked[name]; !slices.Equal(got, []string{want}) {
			t.Errorf("%s is %q", name, got)
		}
	}
	if len(w.asked.Get("state")) < 22 || len(w.asked.Get("code_challenge")) != 43 {
		t.Errorf("the state or the challenge is too short: %v", w.asked)
	}
	if got, want := w.events(), []string{"exchange", "save " + newToken, "browser logout"}; !slices.Equal(got, want) {
		t.Errorf("what happened is %q", got)
	}
	if strings.Contains(out, "may still be logged in") {
		t.Errorf("it warns about the browser: %s", out)
	}
	w.store.only(t, newToken)
}

func TestEachLoginHasItsOwnStateAndChallenge(t *testing.T) {
	w := newWorld(t)
	var states, challenges []string
	for range 2 {
		if _, err := w.run(t.Context(), "login"); err != nil {
			t.Fatal(err)
		}
		states = append(states, w.asked.Get("state"))
		challenges = append(challenges, w.asked.Get("code_challenge"))
	}
	if states[0] == states[1] || challenges[0] == challenges[1] {
		t.Error("two logins have the same state or challenge")
	}
}

// Any page can send the browser to the command's address, so what has no right state may not end the login.
func TestAWrongStateDoesNotEndTheLogin(t *testing.T) {
	w := newWorld(t)
	w.browse = func(link string) {
		for _, query := range []string{"", "code=stranger", "code=stranger&state=wrong", "error=access_denied&state=wrong"} {
			if status := w.visitOnly("http://localhost:8765/callback?" + query); status != http.StatusBadRequest {
				t.Errorf("the answer to %q is %d", query, status)
			}
		}
		if status := w.visitOnly("http://localhost:8765/done"); status != http.StatusBadRequest {
			t.Errorf("the last page is there too early: %d", status)
		}
		w.visit(link)
	}
	if _, err := w.run(t.Context(), "login"); err != nil {
		t.Fatal(err)
	}
	w.store.only(t, newToken)
}

func TestARefusedLogin(t *testing.T) {
	w := newWorld(t)
	w.browse = func(link string) {
		w.visit(callback(link, url.Values{"error": {"access_denied"}, "error_description": {"<b>No\x1b[2J\u202e" + strings.Repeat("long", 200)}}))
		if strings.Contains(w.lastPage, "<b>No") || strings.Contains(w.lastPage, "access_denied") {
			t.Errorf("the page has text from outside: %s", w.lastPage)
		}
	}
	_, err := w.run(t.Context(), "login")
	failsWith(t, err, "Cognito refused the login", "access_denied", "<b>No[2J")
	if text := err.Error(); strings.ContainsAny(text, "\x1b\u202e") || len(text) > 400 {
		t.Errorf("the error isn't safe to print: %q", text)
	}
	w.store.only(t, "")
}

// The browser is logged in to Cognito as soon as there is a code, whatever happens to the code.
func TestACodeThatGivesNoLogin(t *testing.T) {
	leaky := `made-up-code made-up-access-token`
	for name, tc := range map[string]struct {
		status int
		body   string
		says   string
	}{
		"refused":             {http.StatusBadRequest, `{"error":"invalid_grant","error_description":"` + leaky + `"}`, "invalid_grant"},
		"refused with no why": {http.StatusInternalServerError, leaky, "500"},
		"not JSON":            {http.StatusOK, leaky, "can't be read"},
		"no refresh token":    {http.StatusOK, `{"access_token":"` + accessToken + `","token_type":"Bearer"}`, "no refresh token"},
		"a redirect":          {http.StatusFound, leaky, "302"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.grant = func(string) (int, string) { return tc.status, tc.body }
			_, err := w.run(t.Context(), "login")
			failsWith(t, err, tc.says)
			if got, want := w.events(), []string{"exchange", "browser logout"}; !slices.Equal(got, want) {
				t.Errorf("what happened is %q", got)
			}
			contains(t, w.lastPage, "The login didn't work")
			w.store.only(t, "")
		})
	}
}

func TestACodeIsUsedOnce(t *testing.T) {
	w := newWorld(t)
	w.browse = func(link string) {
		again := callback(link, url.Values{"code": {madeUpCode}})
		if status := w.visitOnly(again); status != http.StatusSeeOther {
			t.Errorf("the first answer is %d", status)
		}
		if status := w.visitOnly(again); status != http.StatusBadRequest {
			t.Errorf("the second answer is %d", status)
		}
		w.visit("http://localhost:8765/done")
	}
	if _, err := w.run(t.Context(), "login"); err != nil {
		t.Fatal(err)
	}
	if got, want := w.events(), []string{"exchange", "save " + newToken}; !slices.Equal(got, want) {
		t.Errorf("what happened is %q", got)
	}
}

func TestNoPasswordStoreMeansNoBrowser(t *testing.T) {
	w := newWorld(t)
	w.store.broken = errMadeUp
	_, err := w.run(t.Context(), "login")
	failsWith(t, err, "password store", "made-up failure")
	if w.opened != 0 || w.awsCalls != 0 {
		t.Error("it went on")
	}
}

func TestAPortInUseMeansNoBrowser(t *testing.T) {
	w := newWorld(t)
	taken, err := w.listen()
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(taken)
	port := w.address[strings.LastIndex(w.address, ":")+1:]
	w.outside.listen = func() ([]net.Listener, error) { return listenLocal(port) }
	_, err = w.run(t.Context(), "login")
	failsWith(t, err, "port "+port, "in use")
	if w.opened != 0 {
		t.Error("it opened the browser")
	}
}

func TestABrowserThatDoesNotOpen(t *testing.T) {
	w := newWorld(t)
	open := w.outside.open
	w.outside.open = func(link string) error {
		_ = open(link) // the person does it
		return errMadeUp
	}
	out, err := w.run(t.Context(), "login")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, out, "The browser didn't open")
}

func TestNobodyLogsIn(t *testing.T) {
	w := newWorld(t)
	w.browse = func(string) {}
	w.outside.loginLimit = 20 * time.Millisecond
	_, err := w.run(t.Context(), "login")
	failsWith(t, err, "nobody logged in")

	w.outside.loginLimit = 20 * time.Second
	ctx, cancel := context.WithCancel(t.Context())
	w.browse = func(string) { cancel() }
	_, err = w.run(ctx, "login")
	failsWith(t, err, "stopped")
	w.store.only(t, "")
}

func TestStoppedWhileCognitoIsAsked(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	release := make(chan struct{})
	w.grant = func(string) (int, string) {
		cancel()
		<-release
		return http.StatusOK, `{}`
	}
	w.browse = func(link string) { w.visitOnly(callback(link, url.Values{"code": {madeUpCode}})) }
	time.AfterFunc(50*time.Millisecond, func() { close(release) })
	out, err := w.run(ctx, "login")
	failsWith(t, err, "stopped")
	contains(t, out, "may still be logged in", w.cognito.URL+"/logout?client_id=")
	w.store.only(t, "")
}

func TestTheLastPageIsNotReached(t *testing.T) {
	w := newWorld(t)
	w.outside.doneWait = 20 * time.Millisecond
	w.browse = func(link string) { w.visitOnly(callback(link, url.Values{"code": {madeUpCode}})) }
	out, err := w.run(t.Context(), "login")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, out, "You're logged in to test", "may still be logged in", w.cognito.URL+"/logout?client_id="+madeUpClient+"&logout_uri=http%3A%2F%2Flocalhost%3A8765%2Fdone")
	w.store.only(t, newToken)
}

func TestLoggingInAgain(t *testing.T) {
	for _, refused := range []bool{false, true} {
		w := newWorld(t)
		w.store.saved["jmail/test"] = oldToken
		w.refuseRevoke = refused
		out, err := w.run(t.Context(), "login")
		if err != nil {
			t.Fatal(err)
		}
		saved, revoked := slices.Index(w.events(), "save "+newToken), slices.Index(w.events(), "revoke "+oldToken+" of "+madeUpClient)
		if saved < 0 || revoked < saved {
			t.Errorf("what happened is %q", w.events())
		}
		if strings.Contains(out, "Warning") != refused {
			t.Errorf("with refused %v, it says %s", refused, out)
		}
		w.store.only(t, newToken)
	}
}

// A new login that can't be kept is ended, and the browser is logged out all the same.
func TestTheLoginCannotBeSaved(t *testing.T) {
	for name, tc := range map[string]struct {
		full error
		says string
	}{
		"broken":  {errMadeUp, "didn't take it"},
		"too big": {keyring.ErrSetDataTooBig, "too big"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.store.saved["jmail/test"] = oldToken
			w.store.full = tc.full
			_, err := w.run(t.Context(), "login")
			failsWith(t, err, "couldn't be saved", tc.says)
			got := w.events()
			slices.Sort(got) // the browser and the command go on at the same time
			if want := []string{"browser logout", "exchange", "revoke " + newToken + " of " + madeUpClient}; !slices.Equal(got, want) {
				t.Errorf("what happened is %q", got)
			}
			contains(t, w.lastPage, "The login didn't work")
			w.store.only(t, oldToken)
		})
	}
}

// The store took the new login over the one from before, so that one has to come back: logging out needs it.
func TestTheSavedLoginCannotBeReadBack(t *testing.T) {
	for _, before := range []string{oldToken, ""} {
		w := newWorld(t)
		if before != "" {
			w.store.saved["jmail/test"] = before
		}
		w.store.unread = newToken
		_, err := w.run(t.Context(), "login")
		failsWith(t, err, "couldn't be saved", "didn't take it")
		if strings.Contains(err.Error(), "from before") {
			t.Errorf("it says that the login from before is lost: %v", err)
		}
		if !slices.Contains(w.events(), "revoke "+newToken+" of "+madeUpClient) {
			t.Errorf("what happened is %q", w.events())
		}
		w.store.only(t, before)
	}
}

func TestTheLoginFromBeforeIsLost(t *testing.T) {
	w := newWorld(t)
	w.store.saved["jmail/test"] = oldToken
	w.store.unread, w.store.stuck = newToken, errMadeUp
	_, err := w.run(t.Context(), "login")
	failsWith(t, err, "couldn't be saved", "login from before", "30 days")
}

// A login that is saved while the one from before is ended would be deleted with it, and then nobody could end it.
func TestLogoutHoldsTheLock(t *testing.T) {
	w := newWorld(t)
	w.store.saved["jmail/test"] = oldToken
	w.revoking = func() {
		if !w.locked() {
			t.Error("another command can change the login")
		}
	}
	if _, err := w.run(t.Context(), "logout"); err != nil {
		t.Fatal(err)
	}
	if w.locked() {
		t.Error("the lock is still held")
	}
}

// People take their time in the browser, so other commands have to work meanwhile.
func TestLoginHoldsTheLockOnlyToSave(t *testing.T) {
	w := newWorld(t)
	w.browse = func(link string) {
		if w.locked() {
			t.Error("it holds the lock while the person logs in")
		}
		w.visit(link)
	}
	if _, err := w.run(t.Context(), "login"); err != nil {
		t.Fatal(err)
	}
}

func TestALoginThatCannotGetTheLockIsEnded(t *testing.T) {
	w := newWorld(t)
	unlock, err := w.outside.lock(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	w.outside.lockLimit = 20 * time.Millisecond
	_, err = w.run(t.Context(), "login")
	failsWith(t, err, "couldn't be saved", "another jmail command")
	if !slices.Contains(w.events(), "revoke "+newToken+" of "+madeUpClient) {
		t.Errorf("what happened is %q", w.events())
	}
	w.store.only(t, "")
}

func TestLogout(t *testing.T) {
	w := newWorld(t)
	w.store.saved["jmail/test"] = oldToken
	out, err := w.run(t.Context(), "logout")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, out, "logged out of test")
	if got, want := w.events(), []string{"revoke " + oldToken + " of " + madeUpClient, "delete"}; !slices.Equal(got, want) {
		t.Errorf("what happened is %q", got)
	}
	w.store.only(t, "")
}

func TestLogoutWithNoLogin(t *testing.T) {
	w := newWorld(t)
	out, err := w.run(t.Context(), "logout")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, out, "You aren't logged in to test")
	if w.awsCalls != 0 || len(w.events()) != 0 {
		t.Error("it asked for something")
	}
}

func TestALogoutThatFailsKeepsTheLogin(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil func(*world)
		says  string
	}{
		"refused":     {func(w *world) { w.refuseRevoke = true }, "invalid_request"},
		"unreachable": {func(w *world) { w.cognito.Close() }, "couldn't be reached"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.store.saved["jmail/test"] = oldToken
			tc.spoil(w)
			_, err := w.run(t.Context(), "logout")
			failsWith(t, err, "still logged in", tc.says)
			w.store.only(t, oldToken)
		})
	}
}
