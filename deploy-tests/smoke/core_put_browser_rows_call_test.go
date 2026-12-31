// These are the tests of putBrowserRows, a call of the API core, which makes the account that jmail-web's browser test logs
// in to. They also store the one message that the test opens, so that a new deployment always puts back what it needs. The
// pipeline runs them against each environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// The browser test moves that message and marks it read, so nothing here says where it is or whether it is unread.
package smoke_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/browsermail"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// inBrowserAccount makes the test login web the only member of the browser tests' account, and gives the API for it. It
// skips the test in prod, which has no test logins. No other login may make this call, as it would take over that user.
func inBrowserAccount(t *testing.T) smoke.CoreClient {
	t.Helper()
	if deploytest.EnvironmentType(t) == deploytest.Prod {
		t.Skip("prod has no made-up accounts")
	}
	web := smoke.Core(t).LoggedInAs(smoke.PeopleWeb(t))
	reply := web.PutBrowserRows(smoke.CorePutBrowserRowsRequest{})
	reply.Answered()
	fits(t, "putBrowserRows", reply)
	if reply.Status != http.StatusNoContent {
		t.Fatalf("the status is %d, not 204", reply.Status)
	}
	return web
}

// All that the browser test needs is there: its login has one account, with one thread, whose message can be read.
func TestCoreHasWhatTheBrowserTestOpens(t *testing.T) {
	inBrowserAccount(t)
	web := inBrowserAccount(t) // a repeat changes nothing
	client := typekitClient(t)
	stored, ok, err := browsermail.Store(t.Context(), client)
	if err != nil || !ok {
		t.Fatalf("the message isn't stored: %v", err)
	}

	reply := web.Startup(smoke.CoreStartupRequest{})
	reply.Answered()
	fits(t, "startup", reply)
	var start startupReply
	reply.JSON(&start)
	if start.User.ID != madeup.BrowserUser || len(start.Accounts) != 1 || start.Accounts[0].ID != madeup.BrowserAccount {
		t.Fatal("startup doesn't give exactly the browser tests' account")
	}

	reply = web.ListThreads(listOf(madeup.BrowserAccount, "all"))
	reply.Answered()
	fits(t, "listThreads", reply)
	var page threadPage
	reply.JSON(&page)
	if len(page.Threads) != 1 || page.Threads[0].ID != stored.ThreadID || page.Threads[0].Subject != madeup.BrowserSubject {
		t.Fatal("the account doesn't have exactly the one thread. If the browser test left it in trash, that has to be put right")
	}

	reply = web.GetThread(smoke.CoreGetThreadRequest{
		Acct: madeup.BrowserAccount, Thread: stored.ThreadID, Query: url.Values{"content": {"auto"}},
	})
	reply.Answered()
	fits(t, "getThread", reply)
	var thread readThread
	reply.JSON(&thread)
	if len(thread.Messages) != 1 || thread.Messages[0].Content.Body == nil ||
		!strings.Contains(thread.Messages[0].Content.Body.Text, madeup.BrowserText) {
		t.Error("the thread doesn't have its message with its text")
	}

	beMember(t) // or tester would be refused for having no account
	isNotFound(t, "another login's try", getThread(t, madeup.BrowserAccount, stored.ThreadID))
}

func TestCorePutBrowserRowsNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.PutBrowserRows(smoke.CorePutBrowserRowsRequest{})
	})
}
