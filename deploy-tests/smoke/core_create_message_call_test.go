// These are the tests of createMessage, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each run leaves a few small notes in the made-up account, as nothing may delete them yet.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// aNote is a request to save one, which is for this thread unless that is empty.
func aNote(account, key, thread, text string) smoke.CoreCreateMessageRequest {
	body := map[string]any{
		"type": madeuptype.Note, "fields": map[string]any{"text": map[string]any{"format": "text/plain", "value": text}},
	}
	if thread != "" {
		body["wantedThread"] = thread
	}
	return smoke.CoreCreateMessageRequest{Acct: account, Header: http.Header{"Idempotency-Key": {key}}, Body: body}
}

func createMessage(t *testing.T, request smoke.CoreCreateMessageRequest) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).CreateMessage(request)
	reply.Answered()
	fits(t, "createMessage", reply)
	return reply
}

type savedNote struct {
	MessageID, Version string
	Thread             struct {
		ID, Rev, Preview string
		Count            int
		Seen             bool
	}
}

func saves(t *testing.T, what string, request smoke.CoreCreateMessageRequest) (got savedNote) {
	t.Helper()
	reply := createMessage(t, request)
	is(t, what, reply, http.StatusOK)
	reply.JSON(&got)
	return got
}

// hasRulesForSaved gives the made-up account the starting rules for what somebody saves, if it lacks them. It had its rules before
// there were any of those, and no such account gets new ones by itself.
func hasRulesForSaved(t *testing.T) {
	t.Helper()
	const event = "message.saved"
	all := listDefaultRules(t).Lists
	i := slices.IndexFunc(all, func(l defaultList) bool { return l.When == event })
	if i < 0 {
		t.Fatal("there are no starting rules for it")
	}
	has := ruleIDsFor(t, event)
	for _, r := range all[i].Rules {
		if id, _ := r["id"].(string); !slices.Contains(has, id) {
			putBack(t, r, map[string]any{"at": "last"})
		}
	}
}

// The done-when of 11.1 and 11.7: a note is in the thread that it was written in, or in a new one, and there only once.
func TestCoreCreateMessage(t *testing.T) {
	beMember(t)
	beType(t)
	register(t, madeuptype.Note, madeuptype.Manifest(madeuptype.Note))
	hasRulesForSaved(t)
	mail := arrives(t, "made-up-"+rand.Text(), "", time.Now().UTC(), map[string]any{"suspect": false})
	text, key := "Made up "+rand.Text(), rand.Text()

	in := saves(t, "a note in a thread", aNote(madeup.Account, key, mail.ThreadID, text))
	if in.Thread.ID != mail.ThreadID || in.Thread.Count != 2 || in.Thread.Preview == text {
		t.Error("the note isn't in the thread that it was written in, or the list shows it in place of the mail")
	}
	if again := saves(t, "the same again", aNote(madeup.Account, key, mail.ThreadID, text)); again != in {
		t.Error("the same request gave another message, or changed the thread")
	}
	is(t, "another note with the key", createMessage(t, aNote(madeup.Account, key, mail.ThreadID, text+" and more")), http.StatusConflict)

	var read struct {
		Messages []struct {
			ID, Type string
			Seen     bool
			Content  struct{ Body struct{ Text string } }
		}
	}
	getThread(t, madeup.Account, mail.ThreadID).JSON(&read)
	found := 0
	for _, m := range read.Messages {
		if m.ID == in.MessageID && m.Type == madeuptype.Note && m.Seen && m.Content.Body.Text == text {
			found++
		}
	}
	if found != 1 || len(read.Messages) != 2 {
		t.Errorf("the thread has %d messages, and %d of them are the note as it was written", len(read.Messages), found)
	}

	alone := saves(t, "a note in no thread", aNote(madeup.Account, rand.Text(), "", text))
	if alone.Thread.ID == mail.ThreadID || alone.Thread.Count != 1 || alone.Thread.Preview != text || !alone.Thread.Seen {
		t.Error("a note in no thread isn't in one of its own that shows it, or is unseen")
	}
}

func TestCoreCreateMessageRefusesWhatIsWrong(t *testing.T) {
	beMember(t)
	register(t, madeuptype.Note, madeuptype.Manifest(madeuptype.Note))
	noText, noType := aNote(madeup.Account, rand.Text(), "", ""), aNote(madeup.Account, rand.Text(), "", "a")
	noText.Body.(map[string]any)["fields"] = map[string]any{}
	noType.Body.(map[string]any)["type"] = "nothing"
	wrongAt(t, createMessage(t, noText), http.StatusBadRequest, "invalidRequest", "body", "/fields/text")
	wrongAt(t, createMessage(t, noType), http.StatusBadRequest, "invalidRequest", "body", "/type")
	isNotFound(t, "another account", createMessage(t, aNote(madeup.OtherAccount, rand.Text(), "", "Made up")))
}

func TestCoreCreateMessageNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.CreateMessage(aNote(madeup.Account, rand.Text(), "", "Made up"))
	})
}
