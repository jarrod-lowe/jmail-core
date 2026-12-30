// These are the tests of the rules for a message that arrives. The pipeline runs them against each environment after it has
// deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each run leaves a few small messages in the made-up account, as nothing may delete them yet.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

// arrives stores a message with these variables, whose keys are its own and that of the one that it answers.
func arrives(t *testing.T, own, answers string, at time.Time, variables map[string]any) committed {
	t.Helper()
	m := newMessage(t)
	m.uploadAll(t, "")
	request := m.request(madeup.Account, "d1")
	joins := []string{}
	if answers != "" {
		joins = append(joins, answers)
	}
	body := request.Body.(map[string]any)
	body["sortAt"], body["variables"] = at.Format(time.RFC3339Nano), variables
	body["threading"] = map[string]any{"own": own, "joins": joins}
	return storedAt(t, smoke.Core(t).CommitMessage(request))
}

// isPlaced checks where a thread is, who put it there, and from where. Marking it unread changes nothing, and gives that.
func isPlaced(t *testing.T, thread, place, by, from string) {
	t.Helper()
	reply := modifyThreads(t, madeup.Account, rand.Text(), map[string]any{"id": thread, "read": false})
	var got modifiedThreads
	reply.JSON(&got)
	if reply.Status != http.StatusOK || len(got.Threads) != 1 || got.Threads[0].Thread == nil {
		t.Fatalf("the status is %d, or it isn't the thread", reply.Status)
	}
	now := got.Threads[0].Thread
	if now.Place != place || len(now.Labels) != 1 || now.Labels[0].By != by || now.Labels[0].From != from {
		t.Errorf("the thread is in %s, and not in %s, by %s, from %q", now.Place, place, by, from)
	}
}

// The done-when of step 5.3, on the real thing: new mail brings a thread back from where it was put.
func TestCoreRulesBringAThreadBack(t *testing.T) {
	beMember(t)
	beType(t)
	for _, c := range []struct {
		from          string
		automatic     bool
		to, by, moved string
	}{
		{"archive", false, "inbox", "back-again", "archive"},
		{"listen", false, "now", "answers", "listen"},
		{"listen", true, "listen", "you", "inbox"},
	} {
		prefix, sent := "made-up-"+rand.Text(), time.Now().UTC()
		first := arrives(t, prefix+"-1", "", sent, map[string]any{"suspect": false})
		isPlaced(t, first.ThreadID, "inbox", "core", "")
		move := map[string]any{"id": first.ThreadID, "place": c.from, "seen": lastAtOf(t, first.ThreadID)}
		if reply := modifyThreads(t, madeup.Account, rand.Text(), move); reply.Status != http.StatusOK {
			t.Fatalf("the status of the move is %d, not 200", reply.Status)
		}
		answer := arrives(t, prefix+"-2", prefix+"-1", sent.Add(time.Second), map[string]any{"suspect": false, "automatic": c.automatic})
		if answer.ThreadID != first.ThreadID {
			t.Error("the answer is in another thread")
		}
		isPlaced(t, first.ThreadID, c.to, c.by, c.moved)
	}
}

func TestCoreRulesPutSuspectMailInSpam(t *testing.T) {
	beMember(t)
	beType(t)
	stored := arrives(t, "made-up-"+rand.Text(), "", time.Now().UTC(), map[string]any{"suspect": true})
	isPlaced(t, stored.ThreadID, "spam", "suspect-mail", "")
	if inList(t, "inbox", stored.ThreadID) || !inList(t, "spam", stored.ThreadID) {
		t.Error("the thread is in the inbox's list, or not in that of spam")
	}
}
