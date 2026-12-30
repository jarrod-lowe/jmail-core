package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/typekit/fakecore"
)

// samplesWorld is SSM, and an API with the fake core behind it. GET /threads is as given.
func samplesWorld(t *testing.T, threads func(core *fakecore.Core, w http.ResponseWriter)) (*fakecore.Core, connector) {
	t.Helper()
	core := fakecore.New(t)
	behind, err := url.Parse(core.URL)
	if err != nil {
		t.Fatal(err)
	}
	signed := func(do func(w http.ResponseWriter)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !strings.Contains(r.Header.Get("Authorization"), "/ap-southeast-2/execute-api/") {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			do(w)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /sys/v1/checks/made-up-rows", signed(func(w http.ResponseWriter) {
		core.AddAccount(madeup.Account)
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET /v1/accounts/"+madeup.Account+"/threads", signed(func(w http.ResponseWriter) { threads(core, w) }))
	mux.Handle("/sys/v1/types/", &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(behind)
		r.Out.Host = r.In.Host // which is signed
	}})
	mux.Handle("/upload/", httputil.NewSingleHostReverseProxy(behind))
	api := httptest.NewServer(mux)
	t.Cleanup(api.Close)
	ssm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var asked struct{ Name string }
		if json.NewDecoder(r.Body).Decode(&asked) != nil || asked.Name != "/published/test/jmail-core/api/url" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		_ = json.NewEncoder(w).Encode(map[string]any{"Parameter": map[string]string{"Value": api.URL + "/"}})
	}))
	t.Cleanup(ssm.Close)
	return core, func(context.Context, string) (aws.Config, error) {
		cfg := core.Config()
		cfg.BaseEndpoint = &ssm.URL
		return cfg, nil
	}
}

func inbox(core *fakecore.Core, w http.ResponseWriter) {
	page := threadPage{}
	for _, m := range core.Messages() {
		page.Threads = append(page.Threads, thread{m.ThreadID})
	}
	_ = json.NewEncoder(w).Encode(page)
}

func TestSample(t *testing.T) {
	core, connect := samplesWorld(t, inbox)
	for range 2 {
		var out strings.Builder
		if err := run(t.Context(), []string{"sample", "-env", "test"}, &out, connect); err != nil {
			t.Fatal(err)
		}
		messages := core.Messages()
		newest := messages[len(messages)-1]
		if !strings.Contains(out.String(), newest.ThreadID) {
			t.Errorf("it doesn't say which thread: %s", out.String())
		}
		if newest.Type != "sample" || newest.Account != madeup.Account || len(newest.Files) != 2 {
			t.Errorf("the message is %+v", newest)
		}
	}
	if _, ok := core.Manifest("sample"); !ok {
		t.Error("the type isn't registered")
	}
	if n := len(core.Messages()); n != 2 {
		t.Errorf("two runs made %d messages", n)
	}
}

func TestSampleFails(t *testing.T) {
	for name, tc := range map[string]struct {
		threads func(*fakecore.Core, http.ResponseWriter)
		says    string
	}{
		"it isn't in the list": {
			func(_ *fakecore.Core, w http.ResponseWriter) { _, _ = w.Write([]byte(`{"threads":[]}`)) }, "doesn't have it",
		},
		"the list is refused": {
			func(_ *fakecore.Core, w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) }, "is 403",
		},
		"the list fails": {
			func(_ *fakecore.Core, w http.ResponseWriter) { w.WriteHeader(http.StatusInternalServerError) }, "is 500, not 200",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, connect := samplesWorld(t, tc.threads)
			var out strings.Builder
			err := run(t.Context(), []string{"sample", "-env", "test"}, &out, connect)
			if err == nil || !strings.Contains(explain(err), tc.says) || out.Len() > 0 {
				t.Errorf("the error is %v, and it says %q", err, out.String())
			}
			if err != nil && strings.Contains(explain(err), "127.0.0.1") {
				t.Error("the error has the address")
			}
		})
	}
}

func TestSampleIsOnlyForTest(t *testing.T) {
	for _, env := range []string{"", "prod"} {
		err := run(t.Context(), []string{"sample", "-env", env}, &strings.Builder{},
			func(context.Context, string) (aws.Config, error) {
				t.Error("it asked for a login")
				return aws.Config{}, errors.New("no login")
			})
		if err == nil {
			t.Errorf("%q: there is no error", env)
		}
	}
}
