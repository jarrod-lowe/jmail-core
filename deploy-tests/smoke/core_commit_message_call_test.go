// These are the tests of commitMessage, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// They go by the IDs in the replies. A new thread gets a random ID, and only the messages of a conversation have keys, so
// other replies with the same one are about one message. Each run leaves a few small messages in a made-up account, as
// nothing may delete them yet.
package smoke_test

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// madeUpMessage has the content of its files by their IDs, which are also their roles.
type madeUpMessage struct {
	key   string
	files map[string]string
}

func newMessage(t *testing.T) madeUpMessage {
	t.Helper()
	var content bytes.Buffer
	z := gzip.NewWriter(&content)
	_, err := z.Write([]byte(`{"contractVersion":1,"display":{"text":"Made up"},"text":{"body":"Made up","full":"Made up"}}`))
	if err != nil || z.Close() != nil {
		t.Fatal("the content can't be zipped")
	}
	return madeUpMessage{"made-up-" + rand.Text(), map[string]string{"raw": upload, "content": content.String()}}
}

func hashOf(data string) string {
	hash := sha256.Sum256([]byte(data))
	return hex.EncodeToString(hash[:])
}

// uploadAll prepares the message and uploads its files, less the one that is left out.
func (m madeUpMessage) uploadAll(t *testing.T, except string) {
	t.Helper()
	var files []map[string]any
	for id, data := range m.files {
		files = append(files, map[string]any{
			"id": id, "role": id, "size": len(data), "sha256": hashOf(data), "mediaType": "application/octet-stream",
		})
	}
	reply := smoke.Core(t).PrepareMessage(smoke.CorePrepareMessageRequest{
		Type: madeUpType, Acct: madeup.Account, Body: map[string]any{"dedupeKey": m.key, "files": files},
	})
	reply.Answered()
	fits(t, "prepareMessage", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status of prepareMessage is %d, not 200", reply.Status)
	}
	var got prepared
	reply.JSON(&got)
	if len(got.Uploads) != len(m.files) {
		t.Fatalf("there are %d links, not %d", len(got.Uploads), len(m.files))
	}
	for _, to := range got.Uploads {
		if to.ID == except {
			continue
		}
		if status := put(t, to, m.files[to.ID]); status != http.StatusOK && status != http.StatusPreconditionFailed {
			t.Fatalf("S3's status is %d", status)
		}
	}
}

func (m madeUpMessage) request(account, delivery string) smoke.CoreCommitMessageRequest {
	return smoke.CoreCommitMessageRequest{Type: madeUpType, Acct: account, Body: map[string]any{
		"contractVersion": 1, "dedupeKey": m.key, "deliveryId": delivery, "direction": "in",
		"sortAt": time.Now().UTC().Format(time.RFC3339Nano), "senderVerified": "unknown", "title": "Made up",
		"participants": []any{map[string]any{"role": "from", "address": map[string]any{"kind": madeup.AddressKind, "value": madeup.Address}}},
		"deliveredTo":  []string{madeup.Address}, "variables": map[string]any{"suspect": false, "size": 1.5},
		"files":   []any{map[string]any{"id": "raw", "role": "raw"}},
		"content": map[string]any{"file": "content", "sha256": hashOf(m.files["content"])},
	}}
}

type committed struct {
	MessageID string `json:"messageId"`
	ThreadID  string `json:"threadId"`
}

func storedAt(t *testing.T, reply *deploytest.Reply) committed {
	t.Helper()
	reply.Answered()
	fits(t, "commitMessage", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	var got committed
	reply.JSON(&got)
	if got.MessageID == "" || got.ThreadID == "" {
		t.Fatal("an ID is missing")
	}
	return got
}

func TestCoreCommitMessageOnce(t *testing.T) {
	beType(t) // which makes sure that the type and the account are there
	m := newMessage(t)
	m.uploadAll(t, "")
	first := storedAt(t, smoke.Core(t).CommitMessage(m.request(madeup.Account, "d1")))
	for name, delivery := range map[string]string{"the same delivery": "d1", "another delivery": "d2"} {
		if got := storedAt(t, smoke.Core(t).CommitMessage(m.request(madeup.Account, delivery))); got != first {
			t.Errorf("%s has made another message or thread", name)
		}
	}
	// Core knows now that it has the message.
	reply := smoke.Core(t).PrepareMessage(prepareRequest(madeup.Account, m.key))
	reply.Answered()
	fits(t, "prepareMessage", reply)
	var again prepared
	reply.JSON(&again)
	if !again.Exists || again.MessageID != first.MessageID || len(again.Uploads) != 0 {
		t.Error("prepareMessage doesn't say that the message is stored")
	}

	other := newMessage(t)
	other.uploadAll(t, "")
	if got := storedAt(t, smoke.Core(t).CommitMessage(other.request(madeup.Account, "d1"))); got.MessageID == first.MessageID || got.ThreadID == first.ThreadID {
		t.Error("two messages share an ID or a thread")
	}
}

// The same delivery, several times at once, is one message. This is how DynamoDB's real conflicts are tried.
func TestCoreCommitMessageManyAtOnce(t *testing.T) {
	beType(t)
	m := newMessage(t)
	m.uploadAll(t, "")
	request := m.request(madeup.Account, "d1")
	replies := make([]*deploytest.Reply, 8)
	api := smoke.Core(t)
	var group sync.WaitGroup
	for n := range replies {
		group.Go(func() { replies[n] = api.CommitMessage(request) })
	}
	group.Wait()
	if t.Failed() {
		return
	}
	first := storedAt(t, replies[0])
	for _, reply := range replies[1:] {
		if storedAt(t, reply) != first {
			t.Error("there is more than one message or thread")
		}
	}
}

func TestCoreCommitMessageNeedsItsFiles(t *testing.T) {
	beType(t)
	m := newMessage(t)
	m.uploadAll(t, "raw")
	reply := smoke.Core(t).CommitMessage(m.request(madeup.Account, "d1"))
	reply.Answered()
	fits(t, "commitMessage", reply)
	if reply.Status != http.StatusConflict {
		t.Fatalf("the status is %d, not 409", reply.Status)
	}
	m.uploadAll(t, "") // to start again puts it right
	storedAt(t, smoke.Core(t).CommitMessage(m.request(madeup.Account, "d1")))
}

func TestCoreCommitMessageForNoAccount(t *testing.T) {
	beType(t)
	reply := smoke.Core(t).CommitMessage(newMessage(t).request("madeup0", "d1"))
	reply.Answered()
	fits(t, "commitMessage", reply)
	if reply.Status != http.StatusNotFound {
		t.Errorf("the status is %d, not 404", reply.Status)
	}
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCoreCommitMessageRefusesUnsigned(t *testing.T) {
	smoke.Core(t).Unsigned().CommitMessage(newMessage(t).request(madeup.Account, "d1")).Refused()
}
