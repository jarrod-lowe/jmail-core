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

func markingMessages(account, key, thread string, read bool, messages ...string) smoke.CoreModifyMessagesRequest {
	request := smoke.CoreModifyMessagesRequest{
		Acct: account, Header: http.Header{}, Body: map[string]any{"thread": thread, "messages": messages, "read": read},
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

// The done-when of step 5.6: marking one message leaves the others alone, and the thread is unread while any message is.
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
	unreadAre := func(when string, want ...string) {
		t.Helper()
		var got struct {
			Thread struct {
				Unread bool `json:"unread"`
			} `json:"thread"`
			Messages []struct {
				ID   string `json:"id"`
				Read bool   `json:"read"`
			} `json:"messages"`
		}
		getThread(t, madeup.Account, thread).JSON(&got)
		var unread []string
		for _, m := range got.Messages {
			if !m.Read {
				unread = append(unread, m.ID)
			}
		}
		if len(got.Messages) != 2 || !slices.Equal(unread, want) || got.Thread.Unread != (len(want) > 0) {
			t.Errorf("%s: %d of %d messages are unread, or others than should be, and whether the thread is, is %t",
				when, len(unread), len(got.Messages), got.Thread.Unread)
		}
	}
	mark := func(key string, read, unread bool) (rev string) {
		t.Helper()
		reply := modifyMessages(t, markingMessages(madeup.Account, key, thread, read, older.MessageID))
		if reply.Status != http.StatusOK {
			t.Fatalf("the status is %d, not 200", reply.Status)
		}
		var got struct {
			Thread struct {
				ID     string `json:"id"`
				Rev    string `json:"rev"`
				Unread bool   `json:"unread"`
			} `json:"thread"`
		}
		reply.JSON(&got)
		if got.Thread.ID != thread || got.Thread.Unread != unread {
			t.Errorf("the reply is of another thread, or whether it is unread is %t", got.Thread.Unread)
		}
		return got.Thread.Rev
	}
	unreadAre("at first", newer.MessageID, older.MessageID)
	isNow(t, modifyThreads(t, madeup.Account, rand.Text(), map[string]any{"id": thread, "read": true, "arrived": 2}), false)
	unreadAre("the thread read")

	key := rand.Text()
	mark(key, false, true)
	unreadAre("the older one unread", older.MessageID)
	rev := mark(rand.Text(), true, false)
	unreadAre("the older one read")
	if again := mark(key, false, false); again != rev {
		t.Error("a repeat changed the thread")
	}
	unreadAre("after a repeat")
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
