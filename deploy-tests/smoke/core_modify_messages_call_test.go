// These are the tests of modifyMessages, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each run leaves a few small messages in the made-up account, as nothing may delete them yet.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

func markingMessages(account, key, thread string, seen bool, messages ...string) smoke.CoreModifyMessagesRequest {
	request := smoke.CoreModifyMessagesRequest{
		Acct: account, Header: http.Header{}, Body: map[string]any{"thread": thread, "messages": messages, "seen": seen},
	}
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	return request
}

func modifyMessages(t *testing.T, request smoke.CoreModifyMessagesRequest) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).ModifyMessages(request)
	reply.Answered()
	fits(t, "modifyMessages", reply)
	return reply
}

// The done-when of step 5.6: marking one message leaves the others alone, and the thread is unseen while any message is.
func TestCoreModifyMessagesMarksOne(t *testing.T) {
	beMember(t)
	beType(t)
	prefix, sent := "made-up-"+rand.Text(), time.Now().UTC()
	older := arrives(t, prefix+"-1", "", sent, map[string]any{"suspect": false})
	newer := arrives(t, prefix+"-2", prefix+"-1", sent.Add(time.Second), map[string]any{"suspect": false})
	thread := older.ThreadID
	if newer.ThreadID != thread {
		t.Fatal("the answer is in another thread")
	}
	unseenAre := func(when string, want ...string) {
		t.Helper()
		var got struct {
			Thread struct {
				Seen bool `json:"seen"`
			} `json:"thread"`
			Messages []struct {
				ID   string `json:"id"`
				Seen bool   `json:"seen"`
			} `json:"messages"`
		}
		getThread(t, madeup.Account, thread).JSON(&got)
		var unseen []string
		for _, m := range got.Messages {
			if !m.Seen {
				unseen = append(unseen, m.ID)
			}
		}
		if len(got.Messages) != 2 || !slices.Equal(unseen, want) || got.Thread.Seen == (len(want) > 0) {
			t.Errorf("%s: %d of %d messages are unseen, or others than should be, and whether the thread is seen is %t",
				when, len(unseen), len(got.Messages), got.Thread.Seen)
		}
	}
	mark := func(key string, seen, threadSeen bool) (rev string) {
		t.Helper()
		reply := modifyMessages(t, markingMessages(madeup.Account, key, thread, seen, older.MessageID))
		if reply.Status != http.StatusOK {
			t.Fatalf("the status is %d, not 200", reply.Status)
		}
		var got struct {
			Thread struct {
				ID   string `json:"id"`
				Rev  string `json:"rev"`
				Seen bool   `json:"seen"`
			} `json:"thread"`
		}
		reply.JSON(&got)
		if got.Thread.ID != thread || got.Thread.Seen != threadSeen {
			t.Errorf("the reply is of another thread, or whether it is seen is %t", got.Thread.Seen)
		}
		return got.Thread.Rev
	}
	unseenAre("at first", newer.MessageID, older.MessageID)
	isNow(t, modifyThreads(t, madeup.Account, rand.Text(), map[string]any{"id": thread, "seen": true, "arrived": 2}), false)
	unseenAre("the thread seen")

	key := rand.Text()
	mark(key, false, false)
	unseenAre("the older one unseen", older.MessageID)
	rev := mark(rand.Text(), true, true)
	unseenAre("the older one seen")
	if again := mark(key, false, true); again != rev {
		t.Error("a repeat changed the thread")
	}
	unseenAre("after a repeat")
	if reply := modifyMessages(t, markingMessages(madeup.Account, key, thread, true, older.MessageID)); reply.Status != http.StatusConflict {
		t.Errorf("the key with another request: the status is %d, not 409", reply.Status)
	}
}

func TestCoreModifyMessagesThatAreNotThere(t *testing.T) {
	stored, other := storeMessage(t), storeMessage(t)
	for what, request := range map[string]smoke.CoreModifyMessagesRequest{
		"another account":             markingMessages(madeup.OtherAccount, rand.Text(), stored.ThreadID, true, stored.MessageID),
		"no such thread":              markingMessages(madeup.Account, rand.Text(), noThread, true, stored.MessageID),
		"a message of another thread": markingMessages(madeup.Account, rand.Text(), stored.ThreadID, true, stored.MessageID, other.MessageID),
	} {
		isNotFound(t, what, modifyMessages(t, request))
	}
}

func TestCoreModifyMessagesRefusesWhatIsWrong(t *testing.T) {
	beMember(t)
	for what, request := range map[string]smoke.CoreModifyMessagesRequest{
		"no key":          markingMessages(madeup.Account, "", noThread, true, noThread),
		"a message twice": markingMessages(madeup.Account, rand.Text(), noThread, true, noThread, noThread),
	} {
		if reply := modifyMessages(t, request); reply.Status != http.StatusBadRequest {
			t.Errorf("%s: the status is %d, not 400", what, reply.Status)
		}
	}
}

func TestCoreModifyMessagesNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ModifyMessages(markingMessages(madeup.Account, rand.Text(), noThread, true, noThread))
	})
}
