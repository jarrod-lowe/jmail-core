package fakecore_test

import (
	"encoding/json/v2"
	"net/http"
	"strings"
	"testing"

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
