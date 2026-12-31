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
	"strings"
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
	arrived := arrivedOf(t, stored.ThreadID)
	before := startup(t).Accounts[0].Totals.Inbox
	unreadIs := func(when string, want int) {
		t.Helper()
		if now := startup(t).Accounts[0].Totals.Inbox; now.Total != before.Total || now.Unread != want {
			t.Errorf("%s: the total changed by %d, and the unread is off by %d", when, now.Total-before.Total, now.Unread-want)
		}
	}
	read := map[string]any{"id": stored.ThreadID, "read": true, "arrived": arrived}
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

// Each move can be reversed, with what the reply says. The inbox's totals go by where the thread is.
func TestCoreModifyThreadsMovesAndPutsBack(t *testing.T) {
	stored := storeMessage(t)
	seen := arrivedOf(t, stored.ThreadID)
	before := startup(t).Accounts[0].Totals.Inbox
	move := func(place string, seen int64, problem, wantPlace, wantFrom string) {
		t.Helper()
		reply := modifyThreads(t, madeup.Account, rand.Text(), map[string]any{"id": stored.ThreadID, "place": place, "arrived": seen})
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
	move("trash", 0, "conflict", "inbox", "spam")
}

// The most threads in a call need several transactions. Only two of them are there, so that a run leaves little behind. They
// are the first and the last, so they are in different transactions. Sent twice at once, no thread changes twice.
func TestCoreModifyThreadsTakesAHundred(t *testing.T) {
	first, last := storeMessage(t).ThreadID, storeMessage(t).ThreadID
	before := startup(t).Accounts[0].Totals.Inbox
	changes := make([]map[string]any, 100)
	for i := range changes {
		changes[i] = map[string]any{"id": strings.ToLower(rand.Text()), "place": "archive", "read": true, "arrived": 1}
	}
	changes[0]["id"], changes[0]["arrived"] = first, arrivedOf(t, first)
	changes[99]["id"], changes[99]["arrived"] = last, arrivedOf(t, last)

	key, client := rand.Text(), loggedIn(t)
	replies := make([]*deploytest.Reply, 3)
	var group sync.WaitGroup
	for i := range 2 {
		group.Go(func() { replies[i] = client.ModifyThreads(marking(madeup.Account, key, changes...)) })
	}
	group.Wait()
	replies[2] = client.ModifyThreads(marking(madeup.Account, key, changes...))
	var revs [3][2]string
	for i, reply := range replies {
		reply.Answered()
		fits(t, "modifyThreads", reply)
		var got modifiedThreads
		reply.JSON(&got)
		if reply.Status != http.StatusOK || len(got.Threads) != 100 {
			t.Fatalf("the status is %d, or there aren't 100 results", reply.Status)
		}
		for n, result := range got.Threads {
			if n > 0 && n < 99 {
				if result.Problem != "notFound" || result.Thread != nil {
					t.Fatal("a thread that isn't there has another result")
				}
				continue
			}
			if result.Problem != "" || result.Thread == nil || result.Thread.Place != "archive" || result.Thread.Unread {
				t.Fatal("a thread isn't in the archive, and read")
			}
			revs[i][n/99] = result.Thread.Rev
		}
	}
	if revs[0] != revs[1] || revs[0] != revs[2] {
		t.Error("a thread changed twice")
	}
	if now := startup(t).Accounts[0].Totals.Inbox; now.Total != before.Total-2 || now.Unread != before.Unread-2 {
		t.Errorf("the inbox lost %d threads, and %d unread ones, not 2", before.Total-now.Total, before.Unread-now.Unread)
	}
}

func TestCoreModifyThreadsToNoPlace(t *testing.T) {
	beMember(t)
	for _, place := range []string{"nowhere", "unread", "day"} {
		change := map[string]any{"id": noThread, "place": place, "arrived": 0}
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
