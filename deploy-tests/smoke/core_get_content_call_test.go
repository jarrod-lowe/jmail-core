// These are the tests of getContent, a call of the API core. The pipeline runs them against each environment after it has
// deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each run leaves a small message in a made-up account, as nothing may delete it yet.
package smoke_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// noVersion is a hash that no content has.
var noVersion = strings.Repeat("0", 64)

func getContent(t *testing.T, account, message, version string) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).GetContent(smoke.CoreGetContentRequest{Acct: account, Message: message, Version: version})
	reply.Answered()
	fits(t, "getContent", reply)
	return reply
}

// What a message says comes by itself, for the version that its thread gives and for no other.
func TestCoreGetContentOfAVersion(t *testing.T) {
	stored := storeMessage(t)
	var thread readThread
	getThread(t, madeup.Account, stored.ThreadID).JSON(&thread)
	if len(thread.Messages) != 1 {
		t.Fatal("the thread doesn't have its one message")
	}
	version := thread.Messages[0].Content.Version

	reply := getContent(t, madeup.Account, stored.MessageID, version)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	var body messageBody
	reply.JSON(&body)
	if body.Text != "Made up" {
		t.Error("it doesn't give the text")
	}

	isNotFound(t, "another version", getContent(t, madeup.Account, stored.MessageID, noVersion))
	isNotFound(t, "the message in another account", getContent(t, madeup.OtherAccount, stored.MessageID, version))
	isNotFound(t, "no such message", getContent(t, madeup.Account, noThread, version))
}

func TestCoreGetContentNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.GetContent(smoke.CoreGetContentRequest{Acct: madeup.Account, Message: noThread, Version: noVersion})
	})
}
