// These are the tests of changeMessage, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each run leaves a small note in the made-up account, as nothing may delete it yet.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
	"github.com/jarrod-lowe/jmail-core/typekit"
)

// aChange is a request to make this version of a note say this.
func aChange(account, message, version, text string) smoke.CoreChangeMessageRequest {
	return smoke.CoreChangeMessageRequest{
		Acct: account, Message: message, Header: http.Header{"Idempotency-Key": {rand.Text()}},
		Body: map[string]any{"version": version, "fields": map[string]any{"text": map[string]any{"format": "text/plain", "value": text}}},
	}
}

func changeMessage(t *testing.T, request smoke.CoreChangeMessageRequest) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).ChangeMessage(request)
	reply.Answered()
	fits(t, "changeMessage", reply)
	return reply
}

// The done-when of 11.2: of two changes from one version, the second doesn't replace the first, and a search finds only what the
// note says now.
func TestCoreChangeMessage(t *testing.T) {
	beMember(t)
	register(t, madeuptype.Note, madeuptype.Manifest(madeuptype.Note))
	hasRulesForSaved(t)
	old, now := aWord(), aWord()
	note := saves(t, "a note", aNote(madeup.Account, rand.Text(), "", "Made up "+old))
	finds := func(word string) bool {
		return search(t, `"`+word+`"`).has(typekit.Stored{MessageID: note.MessageID, ThreadID: note.Thread.ID})
	}
	until := func(what, word string, want bool) {
		for try := 1; finds(word) != want; try++ {
			if try == 15 {
				t.Fatalf("whether a search finds %s is %t", what, !want)
			}
			time.Sleep(4 * time.Second)
		}
	}
	until("the note", old, true)

	first := aChange(madeup.Account, note.MessageID, note.Version, "Made up "+now)
	reply := changeMessage(t, first)
	is(t, "a change", reply, http.StatusOK)
	var changed savedNote
	reply.JSON(&changed)
	if changed.MessageID != note.MessageID || changed.Version == note.Version || changed.Thread.ID != note.Thread.ID ||
		changed.Thread.Preview != "Made up "+now || changed.Thread.Rev == note.Thread.Rev {
		t.Error("the reply isn't that of the same note with the new text")
	}
	var again savedNote
	reply = changeMessage(t, first)
	is(t, "the same change again", reply, http.StatusOK)
	if reply.JSON(&again); again != changed {
		t.Error("the same request changed something, or gave another version")
	}
	wrongAt(t, changeMessage(t, aChange(madeup.Account, note.MessageID, note.Version, "Made up too")), http.StatusConflict, "conflict", "body", "/version")

	var read struct {
		Messages []struct {
			EditedAt  *time.Time
			CanChange bool
			Content   struct {
				Version string
				Body    struct{ Text string }
			}
		}
	}
	getThread(t, madeup.Account, note.Thread.ID).JSON(&read)
	if len(read.Messages) != 1 {
		t.Fatalf("the thread has %d messages, and not 1", len(read.Messages))
	}
	if m := read.Messages[0]; m.EditedAt == nil || !m.CanChange || m.Content.Version != changed.Version || !strings.HasSuffix(m.Content.Body.Text, now) {
		t.Error("the thread doesn't show the note as it was changed")
	}
	until("the new text", now, true)
	until("the old text", old, false)
}

func TestCoreChangeMessageRefusesWhatIsWrong(t *testing.T) {
	beMember(t)
	beType(t)
	register(t, madeuptype.Note, madeuptype.Manifest(madeuptype.Note))
	mail := arrives(t, "made-up-"+rand.Text(), "", time.Now().UTC(), map[string]any{"suspect": false})
	version := strings.Repeat("0", 64)
	wrongAt(t, changeMessage(t, aChange(madeup.Account, mail.MessageID, version, "Made up")), http.StatusBadRequest, "invalidRequest", "path", "message")
	isNotFound(t, "no such message", changeMessage(t, aChange(madeup.Account, strings.Repeat("a", 26), version, "Made up")))
	isNotFound(t, "another account", changeMessage(t, aChange(madeup.OtherAccount, mail.MessageID, version, "Made up")))
}

func TestCoreChangeMessageNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ChangeMessage(aChange(madeup.Account, strings.Repeat("a", 26), strings.Repeat("0", 64), "Made up"))
	})
}
