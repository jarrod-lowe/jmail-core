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
			Rev     string `json:"rev"`
			Unread  bool   `json:"unread"`
			Arrived int64  `json:"arrived"`
			Place   string `json:"place"`
			Labels  []struct {
				ID   string `json:"id"`
				By   string `json:"by"`
				From string `json:"from"`
			} `json:"labels"`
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
	lastAt := lastAtOf(t, stored.ThreadID)
	before := startup(t).Accounts[0].Totals.Inbox
	unreadIs := func(when string, want int) {
		t.Helper()
		if now := startup(t).Accounts[0].Totals.Inbox; now.Total != before.Total || now.Unread != want {
			t.Errorf("%s: the total changed by %d, and the unread is off by %d", when, now.Total-before.Total, now.Unread-want)
		}
	}
	read := map[string]any{"id": stored.ThreadID, "read": true, "seen": lastAt}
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

// arrivedOf is what a client says that it has seen of a thread.
func arrivedOf(t *testing.T, thread string) int64 {
	t.Helper()
	reply := getThread(t, madeup.Account, thread)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status of getThread is %d, not 200", reply.Status)
	}
	var got struct {
		Thread struct {
			Arrived int64 `json:"arrived"`
		} `json:"thread"`
	}
	reply.JSON(&got)
	return got.Thread.Arrived
}

// lastAtOf is the old way of saying it, which core takes until the web app has changed. These tests use both.
//
// It is what a client says that it has seen of a thread.
func lastAtOf(t *testing.T, thread string) string {
	t.Helper()
	reply := getThread(t, madeup.Account, thread)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status of getThread is %d, not 200", reply.Status)
	}
	var got struct {
		Thread struct {
			LastAt string `json:"lastAt"`
		} `json:"thread"`
	}
	reply.JSON(&got)
	return got.Thread.LastAt
}

// Each move can be reversed, with what the reply says. The inbox's totals go by where the thread is.
func TestCoreModifyThreadsMovesAndPutsBack(t *testing.T) {
	stored := storeMessage(t)
	seen := lastAtOf(t, stored.ThreadID)
	before := startup(t).Accounts[0].Totals.Inbox
	move := func(place, seen, problem, wantPlace, wantFrom string) {
		t.Helper()
		reply := modifyThreads(t, madeup.Account, rand.Text(), map[string]any{"id": stored.ThreadID, "place": place, "seen": seen})
		var got modifiedThreads
		reply.JSON(&got)
		if reply.Status != http.StatusOK || len(got.Threads) != 1 || got.Threads[0].Thread == nil || got.Threads[0].Problem != problem {
			t.Fatalf("to %s: the status is %d, or it isn't the thread, or its problem isn't %q", place, reply.Status, problem)
		}
		thread := got.Threads[0].Thread
		if thread.Place != wantPlace || len(thread.Labels) != 1 || thread.Labels[0].ID != wantPlace || thread.Labels[0].By != "you" || thread.Labels[0].From != wantFrom {
			t.Errorf("to %s: the thread isn't in %s, by you, from %s", place, wantPlace, wantFrom)
		}
		total := before
		if wantPlace != "inbox" {
			total.Total--
			total.Unread--
		}
		if now := startup(t).Accounts[0].Totals.Inbox; now != total {
			t.Errorf("to %s: the inbox's total is off by %d, and its unread by %d", place, now.Total-total.Total, now.Unread-total.Unread)
		}
	}
	for _, place := range []string{"archive", "trash", "spam"} {
		move(place, seen, "", place, "inbox")
		// It is the newest thread, so it would be on the first page.
		for list, want := range map[string]bool{place: true, "inbox": false, "all": place == "archive", "unread": place == "archive"} {
			if inList(t, list, stored.ThreadID) != want {
				t.Errorf("in %s: whether the list %s has the thread isn't %t", place, list, want)
			}
		}
		move("inbox", seen, "", "inbox", place)
		if inList(t, place, stored.ThreadID) || !inList(t, "inbox", stored.ThreadID) {
			t.Errorf("the thread is still in the list of %s, or isn't back in the inbox's", place)
		}
	}
	// Somebody who hasn't seen its message can't put it where nobody looks.
	move("trash", "2026-01-01T00:00:00Z", "conflict", "inbox", "spam")
}

func TestCoreModifyThreadsToNoPlace(t *testing.T) {
	beMember(t)
	for _, place := range []string{"nowhere", "unread", "day"} {
		change := map[string]any{"id": noThread, "place": place, "seen": "2026-01-01T00:00:00Z"}
		if reply := modifyThreads(t, madeup.Account, rand.Text(), change); reply.Status != http.StatusBadRequest {
			t.Errorf("%s: the status is %d, not 400", place, reply.Status)
		}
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
