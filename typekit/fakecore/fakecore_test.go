package fakecore_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/typekit"
	"github.com/jarrod-lowe/jmail-core/typekit/fakecore"
)

// AWS refuses these, and core never gets them.
func TestUnsignedRequestsAreRefused(t *testing.T) {
	core := fakecore.New(t)
	for _, signature := range []string{"", "AWS4-HMAC-SHA256 made up"} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
			core.URL+"/sys/v1/types/sample/addresses:resolve", strings.NewReader(`{"addresses":[{"kind":"a","value":"b"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", signature)
		reply, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]string
		err = json.UnmarshalRead(reply.Body, &body)
		_ = reply.Body.Close()
		if err != nil || reply.StatusCode != http.StatusForbidden || body["message"] != "Forbidden" {
			t.Errorf("the status is %d, and the body %v", reply.StatusCode, body)
		}
	}
}

// typekit checks a manifest before it sends it, so these come from elsewhere.
func TestBadManifestsAreRefused(t *testing.T) {
	core := fakecore.New(t)
	const good = `{"type":"sample","contractVersion":1,"icon":"message","tone":"plain","audience":"account","summarise":false,` +
		`"words":{"en":{"name":"Sample","count":"{count, plural, one {# sample} other {# samples}}"}}}`
	for _, tc := range []struct {
		name, kind, body string
		status           int
		place            string
	}{
		{"good", "sample", good, http.StatusNoContent, ""},
		{"another's type", "other", good, http.StatusBadRequest, "/type"},
		{"an unknown icon", "sample", strings.Replace(good, `"message"`, `"gone"`, 1), http.StatusBadRequest, "/icon"},
		{"another audience", "sample", strings.Replace(good, `"account"`, `"participants"`, 1), http.StatusConflict, "/audience"},
	} {
		status, body := put(t, core, "/sys/v1/types/"+tc.kind+"/manifest", tc.body)
		if status != tc.status || !strings.Contains(body, tc.place) {
			t.Errorf("%s: the status is %d, and the body %s", tc.name, status, body)
		}
	}
	if m, ok := core.Manifest("sample"); !ok || m.Icon != contract.IconMessage || m.Audience != contract.AudienceAccount {
		t.Errorf("it has %+v", m)
	}
	if _, ok := core.Manifest("other"); ok {
		t.Error("it has a type that didn't register")
	}
}

// put sends a signed request.
func put(t *testing.T, core *fakecore.Core, path, body string) (status int, answer string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, core.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	config := core.Config()
	credentials, err := config.Credentials.Retrieve(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	hash := sha256.Sum256([]byte(body))
	err = v4.NewSigner().SignHTTP(t.Context(), credentials, request, hex.EncodeToString(hash[:]), "execute-api", config.Region, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	reply, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reply.Body.Close() }()
	data, err := io.ReadAll(reply.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply.StatusCode, string(data)
}

// Another config's credentials make another signature.
func TestAWrongSignatureIsRefused(t *testing.T) {
	core := fakecore.New(t)
	config := core.Config()
	config.Region = "us-east-1"
	client, err := typekit.New(core.URL, "sample", config)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Resolve(t.Context(), []contract.Address{{Kind: "a", Value: "b"}}); err == nil {
		t.Error("it was let in")
	}
}
