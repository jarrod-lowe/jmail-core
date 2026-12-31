// These are the tests of prepareMessage, a call of the API core, and of the links that it gives. The pipeline runs them
// against each environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each run leaves a file of a few bytes and some rows in a made-up account, as nothing may delete them yet.
package smoke_test

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

const upload = "made up"

type prepared struct {
	MessageID string `json:"messageId"`
	Exists    bool   `json:"exists"`
	ExpiresAt time.Time
	Uploads   []uploadLink
}

type uploadLink struct {
	ID, URL string
	Headers []struct{ Name, Value string }
}

// prepareRequest is for a message with one file, which has what upload says.
func prepareRequest(account, dedupeKey string) smoke.CorePrepareMessageRequest {
	hash := sha256.Sum256([]byte(upload))
	return smoke.CorePrepareMessageRequest{Type: madeUpType, Acct: account, Body: map[string]any{
		"dedupeKey": dedupeKey,
		"files": []map[string]any{{
			"id": "raw", "role": "raw", "size": len(upload), "sha256": hex.EncodeToString(hash[:]), "mediaType": "text/plain", "charset": "utf-8",
		}},
	}}
}

func prepareMessage(t *testing.T, dedupeKey string) prepared {
	t.Helper()
	reply := smoke.Core(t).PrepareMessage(prepareRequest(madeup.Account, dedupeKey))
	reply.Answered()
	fits(t, "prepareMessage", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	var got prepared
	reply.JSON(&got)
	if got.MessageID == "" || got.Exists || len(got.Uploads) != 1 || !got.ExpiresAt.After(time.Now()) {
		t.Fatal("it isn't a new message with one link that still works")
	}
	return got
}

// put uploads this by a link, and gives the status. It never shows the link, as anyone can read the
// pipeline's log, and whoever has the link can use it.
func put(t *testing.T, to uploadLink, body string) int {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, to.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal("the link isn't a link")
	}
	for _, h := range to.Headers {
		if h.Name != "Content-Length" { // Go sends the length of what there is
			request.Header.Set(h.Name, h.Value)
		}
	}
	reply := askS3(t, request)
	defer func() { _ = reply.Body.Close() }()
	_, _ = io.Copy(io.Discard, reply.Body)
	return reply.StatusCode
}

// askS3 sends a request made from a link, on a connection of its own. S3 closes a connection that has been idle for a few
// seconds, and Go doesn't send a PUT again if that happens as it starts. If there is no answer, it says why, without
// the link.
func askS3(t *testing.T, request *http.Request) *http.Response {
	t.Helper()
	reply, err := (&http.Client{Timeout: 30 * time.Second, Transport: newConnections}).Do(request)
	if err != nil {
		var withLink *url.Error
		if errors.As(err, &withLink) {
			err = withLink.Err
		}
		t.Fatalf("S3 didn't answer: %v", err)
	}
	return reply
}

// newConnections never uses a connection twice, nor one that another test left open.
var newConnections = func() http.RoundTripper {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	return transport
}()

// S3 takes exactly the file that was promised, and only once.
func TestCorePrepareMessageLinksTakeOnlyThatFile(t *testing.T) {
	beType(t) // which makes sure that the type and the account are there
	to := prepareMessage(t, "made-up-"+rand.Text())
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"as long, but with another checksum", "made UP", http.StatusBadRequest},
		{"longer", upload + "!", http.StatusForbidden},
		{"as promised", upload, http.StatusOK},
		{"as promised, but there already", upload, http.StatusPreconditionFailed},
	} {
		if status := put(t, to.Uploads[0], tc.body); status != tc.status {
			t.Errorf("%s: S3's status is %d, not %d", tc.name, status, tc.status)
		}
	}
}

// A type may ask again, such as when its first try was cut off.
func TestCorePrepareMessageTwice(t *testing.T) {
	beType(t)
	key := "made-up-" + rand.Text()
	first, second := prepareMessage(t, key), prepareMessage(t, key)
	if first.MessageID != second.MessageID {
		t.Error("the same message got two IDs")
	}
	if other := prepareMessage(t, key+"-other"); other.MessageID == first.MessageID {
		t.Error("two messages got one ID")
	}
}

func TestCorePrepareMessageForNoAccount(t *testing.T) {
	beType(t)
	reply := smoke.Core(t).PrepareMessage(prepareRequest("madeup0", "made-up"))
	reply.Answered()
	fits(t, "prepareMessage", reply)
	if reply.Status != http.StatusNotFound {
		t.Errorf("the status is %d, not 404", reply.Status)
	}
	if string(reply.Body) != `{"error":{"kind":"notFound"}}` {
		t.Error("the body is not exactly the error shape with the kind notFound")
	}
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCorePrepareMessageRefusesUnsigned(t *testing.T) {
	smoke.Core(t).Unsigned().PrepareMessage(prepareRequest(madeup.Account, "made-up")).Refused()
}
