package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestTheLocalServerAnswersOnlyTheBrowser(t *testing.T) {
	for name, tc := range map[string]struct {
		method, host, path string
		status             int
	}{
		"another host":   {http.MethodGet, "madeup.example:8765", "/callback?state=right&code=a", http.StatusForbidden},
		"another port":   {http.MethodGet, "localhost:80", "/callback?state=right&code=a", http.StatusForbidden},
		"a post":         {http.MethodPost, "localhost:8765", "/callback?state=right&code=a", http.StatusMethodNotAllowed},
		"a head":         {http.MethodHead, "localhost:8765", "/callback?state=right&code=a", http.StatusMethodNotAllowed},
		"another page":   {http.MethodGet, "localhost:8765", "/", http.StatusNotFound},
		"no code":        {http.MethodGet, "localhost:8765", "/callback?state=right", http.StatusBadRequest},
		"done too early": {http.MethodGet, "localhost:8765", "/done", http.StatusBadRequest},
		"a code":         {http.MethodGet, "localhost:8765", "/callback?state=right&code=a", http.StatusSeeOther},
	} {
		t.Run(name, func(t *testing.T) {
			codes := 0
			b := newBrowserReturn("right", "https://madeup.example/logout", func(string) error { codes++; return nil })
			request := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			request.Host = tc.host
			answer := httptest.NewRecorder()
			b.ServeHTTP(answer, request)
			if answer.Code != tc.status {
				t.Errorf("the status is %d", answer.Code)
			}
			if want := tc.status == http.StatusSeeOther; (codes == 1) != want {
				t.Errorf("%d codes were used", codes)
			}
			if answer.Header().Get("Cache-Control") != "no-store" || answer.Header().Get("Referrer-Policy") != "no-referrer" {
				t.Errorf("the headers are %v", answer.Header())
			}
		})
	}
}

func TestItListensOnlyOnThisComputer(t *testing.T) {
	// A port that was free a moment ago may be taken, so there are a few tries.
	var listeners []net.Listener
	var port string
	for range 10 {
		free, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_, port, _ = net.SplitHostPort(free.Addr().String())
		_ = free.Close()
		if listeners, err = listenLocal(port); err == nil {
			break
		}
	}
	defer closeAll(listeners)
	var hosts []string
	for _, l := range listeners {
		host, _, _ := net.SplitHostPort(l.Addr().String())
		hosts = append(hosts, host)
	}
	want := []string{"127.0.0.1"}
	if v6, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp6", "[::1]:0"); err == nil {
		_ = v6.Close()
		want = append(want, "::1")
	}
	if !slices.Equal(hosts, want) {
		t.Errorf("it listens on %q, not %q", hosts, want)
	}
}

func TestThePortIsInUseOnIPv6(t *testing.T) {
	taken, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp6", "[::1]:0")
	if err != nil {
		t.Skip("this computer has no IPv6")
	}
	defer func() { _ = taken.Close() }()
	_, port, _ := net.SplitHostPort(taken.Addr().String())
	listeners, err := listenLocal(port)
	closeAll(listeners)
	if !errors.Is(err, errPortInUse) {
		t.Errorf("the error is %v", err)
	}
	// It lets go of the IPv4 address.
	again, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	_ = again.Close()
}
