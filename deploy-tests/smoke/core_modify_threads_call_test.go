// These are the tests of modifyThreads, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Nothing else changes the made-up account while they run, so they can compare its totals. Each run leaves a small message
// there, as nothing may delete it yet.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"sync"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

type modifiedThreads struct {
	Threads []struct {
		ID     string `json:"id"`
		Thread *struct {
			Rev    string `json:"rev"`
			Unread bool   `json:"unread"`
		} `json:"thread"`
		Problem string `json:"problem"`
	} `json:"threads"`
}

func marking(account, key string, changes ...map[string]any) smoke.CoreModifyThreadsRequest {
	request := smoke.CoreModifyThreadsRequest{Acct: account, Header: http.Header{}, Body: map[string]any{"threads": changes}}
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	return request
}

func modifyThreads(t *testing.T, account, key string, changes ...map[string]any) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).ModifyThreads(marking(account, key, changes...))
	reply.Answered()
	fits(t, "modifyThreads", reply)
	return reply
}

// isNow gives the rev of the thread, which must be the only one in the reply, and read or unread as wanted.
func isNow(t *testing.T, reply *deploytest.Reply, unread bool) string {
	t.Helper()
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	var got modifiedThreads
	reply.JSON(&got)
	if len(got.Threads) != 1 || got.Threads[0].Thread == nil {
		t.Fatal("the thread isn't in the reply")
	}
	if got.Threads[0].Thread.Unread != unread {
		t.Errorf("unread is %t", !unread)
	}
	return got.Threads[0].Thread.Rev
}

// The done-when of step 5.1: sent twice, at once and later, it changes things once, and the reply gives the new state.
func TestCoreModifyThreadsMarksReadOnce(t *testing.T) {
	stored := storeMessage(t)
	var got struct {
		Thread struct {
			LastAt string `json:"lastAt"`
		} `json:"thread"`
	}
	getThread(t, madeup.Account, stored.ThreadID).JSON(&got)
	before := startup(t).Accounts[0].Totals.Inbox
	unreadIs := func(when string, want int) {
		t.Helper()
		if now := startup(t).Accounts[0].Totals.Inbox; now.Total != before.Total || now.Unread != want {
			t.Errorf("%s: the total changed by %d, and the unread is off by %d", when, now.Total-before.Total, now.Unread-want)
		}
	}
	read := map[string]any{"id": stored.ThreadID, "read": true, "seen": got.Thread.LastAt}
	unread := map[string]any{"id": stored.ThreadID, "read": false}

	key := rand.Text()
	replies := make([]*deploytest.Reply, 2)
	client := loggedIn(t)
	var group sync.WaitGroup
	for i := range replies {
		group.Go(func() { replies[i] = client.ModifyThreads(marking(madeup.Account, key, read)) })
	}
	group.Wait()
	revs := make([]string, len(replies))
	for i, reply := range replies {
		reply.Answered()
		fits(t, "modifyThreads", reply)
		revs[i] = isNow(t, reply, false)
	}
	if revs[0] != revs[1] {
		t.Error("two repeats at once changed the thread twice")
	}
	unreadIs("read", before.Unread-1)

	rev := isNow(t, modifyThreads(t, madeup.Account, rand.Text(), unread), true)
	unreadIs("unread", before.Unread)
	if again := isNow(t, modifyThreads(t, madeup.Account, key, read), true); again != rev {
		t.Error("a late repeat changed the thread")
	}
	unreadIs("a late repeat", before.Unread)

	reply := modifyThreads(t, madeup.Account, key, unread)
	if reply.Status != http.StatusConflict {
		t.Errorf("the key with another request: the status is %d, not 409", reply.Status)
	}
}

func TestCoreModifyThreadsThatAreNotTheCallers(t *testing.T) {
	stored := storeMessage(t)
	isNotFound(t, "another account", modifyThreads(t, madeup.OtherAccount, rand.Text(), map[string]any{"id": stored.ThreadID, "read": false}))

	reply := modifyThreads(t, madeup.Account, rand.Text(), map[string]any{"id": noThread, "read": false})
	var got modifiedThreads
	reply.JSON(&got)
	if reply.Status != http.StatusOK || len(got.Threads) != 1 || got.Threads[0].Problem != "notFound" || got.Threads[0].Thread != nil {
		t.Errorf("no such thread: the status is %d, or there is one", reply.Status)
	}
}

func TestCoreModifyThreadsNeedsAKey(t *testing.T) {
	beMember(t)
	if reply := modifyThreads(t, madeup.Account, "", map[string]any{"id": noThread, "read": false}); reply.Status != http.StatusBadRequest {
		t.Errorf("the status is %d, not 400", reply.Status)
	}
}

func TestCoreModifyThreadsNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ModifyThreads(marking(madeup.Account, rand.Text(), map[string]any{"id": noThread, "read": false}))
	})
}
