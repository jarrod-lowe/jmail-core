// These are the tests of getThread, a call of the API core. The pipeline runs them against each environment after it has
// deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each run leaves a small message in a made-up account, as nothing may delete it yet.
package smoke_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// noThread is an ID that no thread and no message has, as neither can be all one letter by chance.
var noThread = strings.Repeat("a", 26)

type readThread struct {
	Thread struct {
		ID string `json:"id"`
	} `json:"thread"`
	Messages []struct {
		ID      string `json:"id"`
		Content struct {
			Version string       `json:"version"`
			Body    *messageBody `json:"body"`
		} `json:"content"`
	} `json:"messages"`
	More bool `json:"more"`
}

type messageBody struct {
	Text string `json:"text"`
}

func getThread(t *testing.T, account, thread string) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).GetThread(smoke.CoreGetThreadRequest{Acct: account, Thread: thread, Query: url.Values{"content": {"auto"}}})
	reply.Answered()
	fits(t, "getThread", reply)
	return reply
}

func isNotFound(t *testing.T, what string, reply *deploytest.Reply) {
	t.Helper()
	if reply.Status != http.StatusNotFound {
		t.Errorf("%s: the status is %d, not 404", what, reply.Status)
	}
	if string(reply.Body) != `{"error":{"kind":"notFound"}}` {
		t.Errorf("%s: the body is not exactly the error shape with the kind notFound", what)
	}
}

// storeMessage stores a made-up message, whose text is "Made up", in the account that the login can read.
func storeMessage(t *testing.T) committed {
	t.Helper()
	beMember(t)
	beType(t)
	m := newMessage(t)
	m.uploadAll(t, "")
	return storedAt(t, smoke.Core(t).CommitMessage(m.request(madeup.Account, "d1")))
}

// A thread and its text come in one call.
func TestCoreGetThreadWithItsText(t *testing.T) {
	stored := storeMessage(t)

	reply := getThread(t, madeup.Account, stored.ThreadID)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	var got readThread
	reply.JSON(&got)
	if got.Thread.ID != stored.ThreadID || got.More || len(got.Messages) != 1 || got.Messages[0].ID != stored.MessageID {
		t.Fatal("it isn't the thread with its one message")
	}
	content := got.Messages[0].Content
	if content.Body == nil || content.Body.Text != "Made up" {
		t.Error("the message doesn't come with its text")
	}

	isNotFound(t, "the thread in another account", getThread(t, madeup.OtherAccount, stored.ThreadID))
	isNotFound(t, "no such thread", getThread(t, madeup.Account, noThread))
}

func TestCoreGetThreadFromACursor(t *testing.T) {
	stored := storeMessage(t)
	for before, want := range map[string]int{sinceTheEnd: 1, sinceTheStart: 0} {
		reply := loggedIn(t).GetThread(smoke.CoreGetThreadRequest{
			Acct: madeup.Account, Thread: stored.ThreadID, Query: url.Values{"before": {before}},
		})
		reply.Answered()
		fits(t, "getThread", reply)
		if reply.Status != http.StatusOK {
			t.Fatalf("the status is %d, not 200", reply.Status)
		}
		var got readThread
		reply.JSON(&got)
		if got.Thread.ID != stored.ThreadID || len(got.Messages) != want || got.More {
			t.Errorf("before %s, it gives %d messages, not %d, or not the thread", before, len(got.Messages), want)
		}
	}
}

func TestCoreGetThreadNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.GetThread(smoke.CoreGetThreadRequest{Acct: madeup.Account, Thread: noThread})
	})
}

func TestCoreGetThreadWithUnknownContent(t *testing.T) {
	beMember(t)
	reply := loggedIn(t).GetThread(smoke.CoreGetThreadRequest{
		Acct: madeup.Account, Thread: noThread, Query: url.Values{"content": {"nonsense"}},
	})
	reply.Answered()
	fits(t, "getThread", reply)
	if reply.Status != http.StatusBadRequest {
		t.Errorf("the status is %d, not 400", reply.Status)
	}
}
