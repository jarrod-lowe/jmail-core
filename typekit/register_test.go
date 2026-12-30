package typekit_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/typekit"
	"github.com/jarrod-lowe/jmail-core/typekit/fakecore"
)

func TestRegister(t *testing.T) {
	core, client := start(t)
	m := manifest()
	m.Icon = contract.IconEnvelope
	for range 2 {
		if err := client.Register(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	if got, ok := core.Manifest("sample"); !ok || got.Icon != m.Icon || got.Words["en"][contract.PhraseName] != "Sample" {
		t.Errorf("core has %+v", got)
	}
}

// Nothing is sent, as core would only refuse it.
func TestRegisterChecksFirst(t *testing.T) {
	for name, change := range map[string]func(*contract.Manifest){
		"no English":     func(m *contract.Manifest) { m.Words = nil },
		"another's type": func(m *contract.Manifest) { m.Type = "other" },
	} {
		core, client := unregistered(t)
		m := manifest()
		change(&m)
		err := client.Register(t.Context(), m)
		if e, ok := errors.AsType[*typekit.Error](err); !ok || e.Call != typekit.CallRegister || typekit.Hopeless(err) {
			t.Errorf("%s: the error is %v", name, err)
		}
		if core.Requests(typekit.CallRegister) != 0 {
			t.Errorf("%s: it asked core", name)
		}
	}
}

// The messages have to wait in the queue, whatever is wrong with the manifest.
func TestNoErrorOfRegisterIsHopeless(t *testing.T) {
	for _, status := range []int{400, 403, 404, 409, 413, 422, 500, fakecore.Lost} {
		core, client := unregistered(t)
		core.Fail(typekit.CallRegister, status, status, status)
		err := client.Register(t.Context(), manifest())
		if err == nil || typekit.Hopeless(err) {
			t.Errorf("%d: the error is %v", status, err)
		}
		safe(t, err, core)
	}
}

func TestAChangedAudienceIsRefused(t *testing.T) {
	core, client := start(t)
	m := manifest()
	m.Audience = contract.AudienceAccount
	err := client.Register(t.Context(), m)
	e, ok := errors.AsType[*typekit.Error](err)
	if !ok || e.Kind != typekit.KindConflict || !slices.Equal(e.Fields, []typekit.Field{{In: "body", Name: "/audience"}}) {
		t.Errorf("the error is %v", err)
	}
	if got, _ := core.Manifest("sample"); got.Audience != contract.AudienceParticipants {
		t.Error("core has the new audience")
	}
	if _, err := client.Store(t.Context(), account, message()); err != nil { // the type carries on
		t.Error(err)
	}
}

func TestStoreOfAnUnregisteredType(t *testing.T) {
	core, client := unregistered(t)
	_, err := client.Store(t.Context(), account, message())
	e, ok := errors.AsType[*typekit.Error](err)
	if !ok || e.Call != typekit.CallPrepare || e.Kind != typekit.KindConflict || typekit.Hopeless(err) {
		t.Errorf("the error is %v", err)
	}
	if core.Requests(typekit.CallPrepare) != 1 || core.Requests(typekit.CallRegister) != 0 {
		t.Error("it tried again, or registered nothing")
	}
	safe(t, err, core)
}

// Core was down when the function started.
func TestStoreRegistersTheType(t *testing.T) {
	core, client := unregistered(t)
	core.Fail(typekit.CallRegister, 500, 500, 500)
	m := manifest()
	if err := client.Register(t.Context(), m); err == nil {
		t.Fatal("there is no error")
	}
	m.Words["en"][contract.PhraseName] = "Changed" // the client has its own copy
	if _, err := client.Store(t.Context(), account, message()); err != nil {
		t.Fatal(err)
	}
	if got, ok := core.Manifest("sample"); !ok || got.Words["en"][contract.PhraseName] != "Sample" || len(core.Messages()) != 1 {
		t.Error("the type isn't registered as it was, or the message isn't there")
	}
}

// forgetful gives a client whose type is registered, and a core that says so many times, in answer to this call, that it
// isn't.
func forgetful(t *testing.T, call typekit.Call, times int) (*fakecore.Core, *typekit.Client) {
	t.Helper()
	core := fakecore.New(t)
	core.AddAccount(account)
	behind, err := url.Parse(core.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(behind)
		r.Out.Host = r.In.Host // which is signed
	}}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if times == 0 || !strings.HasSuffix(r.URL.Path, string(call)) {
			proxy.ServeHTTP(w, r)
			return
		}
		times--
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"kind":"conflict","fields":[{"in":"path","name":"type"}]}}`))
	}))
	t.Cleanup(front.Close)
	client, err := typekit.New(front.URL, "sample", core.Config())
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Register(t.Context(), manifest()); err != nil {
		t.Fatal(err)
	}
	return core, client
}

// Core forgets the type between the two calls, which only a mistake of the owner's can do.
func TestStoreRegistersTheTypeAtCommit(t *testing.T) {
	core, client := forgetful(t, typekit.CallCommit, 1)
	if _, err := client.Store(t.Context(), account, message()); err != nil {
		t.Fatal(err)
	}
	if n := core.Requests(typekit.CallRegister); n != 2 {
		t.Errorf("it registered %d times", n)
	}
}

func TestStoreWhenCoreRefusesTheManifest(t *testing.T) {
	core, client := unregistered(t)
	core.Fail(typekit.CallRegister, 400, 400)
	if err := client.Register(t.Context(), manifest()); err == nil {
		t.Fatal("there is no error")
	}
	_, err := client.Store(t.Context(), account, message())
	if e, ok := errors.AsType[*typekit.Error](err); !ok || e.Call != typekit.CallRegister || typekit.Hopeless(err) {
		t.Errorf("the error is %v", err)
	}
	if n := core.Requests(typekit.CallRegister); n != 2 {
		t.Errorf("it registered %d times", n)
	}
	safe(t, err, core)
}

// Core says each time that the type isn't registered, though it takes the manifest.
func TestStoreStopsRegistering(t *testing.T) {
	core, client := forgetful(t, typekit.CallPrepare, 100)
	if _, err := client.Store(t.Context(), account, message()); err == nil || typekit.Hopeless(err) {
		t.Errorf("the error is %v", err)
	}
	if n := core.Requests(typekit.CallRegister); n != 3 { // Register's own, and two of Store's
		t.Errorf("it registered %d times", n)
	}
}

func TestManyGoroutinesStoreAndRegister(t *testing.T) {
	core, client := unregistered(t)
	core.Fail(typekit.CallRegister, 400)
	_ = client.Register(t.Context(), manifest())
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if err := client.Register(t.Context(), manifest()); err != nil {
				t.Error(err)
			}
		})
		group.Go(func() {
			if _, err := client.Store(t.Context(), account, message()); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if n := len(core.Messages()); n != 1 {
		t.Errorf("there are %d messages", n)
	}
}
