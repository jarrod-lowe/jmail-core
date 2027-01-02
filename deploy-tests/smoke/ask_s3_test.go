package smoke_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// This needs no environment: a server here drops connections as S3 does now and then.
func TestUntilAnswered(t *testing.T) {
	for name, tc := range map[string]struct {
		drops, status, asked int
		answered             bool
	}{
		"an answer":                    {0, http.StatusOK, 1, true},
		"a refusal is an answer":       {0, http.StatusForbidden, 1, true},
		"so is an error of S3's":       {0, http.StatusServiceUnavailable, 1, true},
		"dropped twice, then answered": {2, http.StatusOK, 3, true},
		"always dropped":               {9, http.StatusOK, 3, false},
	} {
		t.Run(name, func(t *testing.T) {
			var busy sync.Mutex // the server answers each attempt at a time of its own
			asked, said, got := 0, 0, ""
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				busy.Lock()
				defer busy.Unlock()
				asked, got = asked+1, string(body)
				if asked <= tc.drops {
					panic(http.ErrAbortHandler) // closes the connection without an answer
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, server.URL+"/secret", strings.NewReader(upload))
			if err != nil {
				t.Fatal(err)
			}
			reply, err := untilAnswered(&http.Client{Transport: newConnections}, request, func(why error) {
				said++
				if strings.Contains(why.Error(), "secret") {
					t.Error("it shows the link")
				}
			})
			if err == nil {
				defer func() { _ = reply.Body.Close() }()
				if reply.StatusCode != tc.status {
					t.Errorf("the status is %d, not %d", reply.StatusCode, tc.status)
				}
			} else if strings.Contains(err.Error(), "secret") {
				t.Error("it shows the link")
			}
			busy.Lock()
			defer busy.Unlock()
			if (err == nil) != tc.answered || asked != tc.asked || said != tc.asked-1 || got != upload {
				t.Errorf("answered: %v, asked %d times, said so %d times, and the last body was %q", err == nil, asked, said, got)
			}
		})
	}
}
