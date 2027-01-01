// These are the tests of listThreads, a call of the API core, and of what startup says of the same lists. The pipeline
// runs them against each environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Nothing else changes the made-up account while they run, so they can compare its totals.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

type threadPage struct {
	Threads []listedThread `json:"threads"`
	More    bool           `json:"more"`
	Next    string         `json:"next"`
}

type listedThread struct {
	ID      string `json:"id"`
	Subject string `json:"subject"`
	Unread  bool   `json:"unread"`
	Place   string `json:"place"`
	Types   []struct {
		Type  string `json:"type"`
		Count int    `json:"count"`
	} `json:"types"`
}

type startupReply struct {
	User struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"user"`
	Accounts []struct {
		ID          string      `json:"id"`
		Name        string      `json:"name"`
		Language    string      `json:"language"`
		TimeZone    string      `json:"timeZone"`
		DayStartsAt int         `json:"dayStartsAt"`
		Counts      []listCount `json:"counts"`
		Totals      struct {
			Inbox struct{ Total, Unread int } `json:"inbox"`
		} `json:"totals"`
		Inbox       threadPage `json:"inbox"`
		Labels      []label    `json:"labels"`
		LiveChannel string     `json:"liveChannel"`
	} `json:"accounts"`
	Places []struct {
		ID        string `json:"id"`
		Icon      string `json:"icon"`
		Tab       string `json:"tab"`
		Order     int    `json:"order"`
		CanMoveTo bool   `json:"canMoveTo"`
	} `json:"places"`
	Types []messageType `json:"types"`
	Words struct {
		Version   string   `json:"version"`
		Languages []string `json:"languages"`
	} `json:"words"`
	DefaultRules struct {
		Version string `json:"version"`
	} `json:"defaultRules"`
	RuleParts struct {
		Version string `json:"version"`
	} `json:"ruleParts"`
}

type listCount struct {
	List   string `json:"list"`
	Total  int    `json:"total"`
	Unread int    `json:"unread"`
}

// countOf is a list's count, or nothing if startup doesn't give one.
func countOf(counts []listCount, list string) listCount {
	i := slices.IndexFunc(counts, func(one listCount) bool { return one.List == list })
	if i < 0 {
		return listCount{}
	}
	return counts[i]
}

type messageType struct {
	Type         string   `json:"type"`
	Icon         string   `json:"icon"`
	Tone         string   `json:"tone"`
	Audience     string   `json:"audience"`
	AddressKinds []string `json:"addressKinds"`
}

func listOf(account, list string) smoke.CoreListThreadsRequest {
	return smoke.CoreListThreadsRequest{Acct: account, Query: url.Values{"list": {list}}}
}

// startup gives the reply, which must name the made-up user, and only the two made-up accounts that they are a member of,
// of which the first is the one to use. What is in it is never shown, as anyone can read the pipeline's log.
func startup(t *testing.T) startupReply {
	t.Helper()
	reply := loggedIn(t).Startup(smoke.CoreStartupRequest{})
	reply.Answered()
	fits(t, "startup", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status of startup is %d, not 200", reply.Status)
	}
	var got startupReply
	reply.JSON(&got)
	if got.User.ID != madeup.User || got.User.Name != madeup.UserName {
		t.Fatal("startup doesn't name the made-up user")
	}
	if len(got.Accounts) != 2 || got.Accounts[1].ID != madeup.ProofAccount || got.Accounts[0].ID != madeup.Account || got.Accounts[0].Name != madeup.AccountName ||
		got.Accounts[0].Language != madeup.Language {
		t.Fatal("startup doesn't give exactly the made-up user's accounts")
	}
	return got
}

func TestCoreListThreadsHasANewMessageFirst(t *testing.T) {
	beType(t)
	started := startup(t).Accounts[0]
	before := started.Totals.Inbox
	m := newMessage(t)
	m.uploadAll(t, "")
	stored := storedAt(t, smoke.Core(t).CommitMessage(m.request(madeup.Account, "d1")))
	// Another delivery changes the thread, and counts for nothing.
	storedAt(t, smoke.Core(t).CommitMessage(m.request(madeup.Account, "d2")))

	isFirst := func(where string, page threadPage) {
		t.Helper()
		if len(page.Threads) == 0 || page.Threads[0].ID != stored.ThreadID {
			t.Errorf("%s doesn't have the new thread first", where)
			return
		}
		if first := page.Threads[0]; first.Subject != "Made up" || !first.Unread || first.Place != "inbox" {
			t.Errorf("%s doesn't show the new thread as it is", where)
		}
	}
	for _, list := range []string{"inbox", "all", "unread"} {
		reply := loggedIn(t).ListThreads(listOf(madeup.Account, list))
		reply.Answered()
		fits(t, "listThreads", reply)
		if reply.Status != http.StatusOK {
			t.Errorf("the status for %s is %d, not 200", list, reply.Status)
			continue
		}
		var page threadPage
		reply.JSON(&page)
		isFirst(list, page)
	}
	after := startup(t).Accounts[0]
	isFirst("startup", after.Inbox)
	if after.Totals.Inbox.Total != before.Total+1 || after.Totals.Inbox.Unread != before.Unread+1 {
		t.Errorf("the total went up by %d and the unread by %d, not each by 1",
			after.Totals.Inbox.Total-before.Total, after.Totals.Inbox.Unread-before.Unread)
	}
	for _, list := range []string{"inbox", "unread"} {
		was, is := countOf(started.Counts, list), countOf(after.Counts, list)
		if is.List != list || is.Total != was.Total+1 || is.Unread != was.Unread+1 {
			t.Errorf("the count of %s went up by %d, and its unread by %d, not each by 1", list, is.Total-was.Total, is.Unread-was.Unread)
		}
	}
	if len(after.Counts) != 7 {
		t.Errorf("startup counts %d lists", len(after.Counts))
	}
}

// A reply comes first, and then the original and another reply at the same moment. They make one thread, with the subject
// of the original. A suspect one with the same keys isn't in it.
func TestCoreListThreadsHasAConversationAsOne(t *testing.T) {
	beType(t)
	prefix, sent := "made-up-"+rand.Text()+"-", time.Now().UTC()
	said := func(n int, suspect bool) smoke.CoreCommitMessageRequest {
		m := newMessage(t)
		m.uploadAll(t, "")
		request := m.request(madeup.Account, "d1")
		joins := []string{}
		for before := n - 1; before >= 0; before-- {
			joins = append(joins, prefix+strconv.Itoa(before))
		}
		body := request.Body.(map[string]any)
		body["title"] = "Made up " + strconv.Itoa(n)
		body["sortAt"] = sent.Add(time.Duration(n) * time.Millisecond).Format(time.RFC3339Nano)
		body["threading"] = map[string]any{"own": prefix + strconv.Itoa(n), "joins": joins}
		body["variables"] = map[string]any{"suspect": suspect}
		body["participants"] = []any{
			map[string]any{"role": "from", "address": map[string]any{"kind": madeup.AddressKind, "value": "someone-else@madeup.example"}},
			map[string]any{"role": "to", "address": map[string]any{"kind": madeup.AddressKind, "value": madeup.Address}},
		}
		return request
	}
	api := smoke.Core(t)
	first := storedAt(t, api.CommitMessage(said(1, false)))
	requests := []smoke.CoreCommitMessageRequest{said(0, false), said(2, false)}
	replies := make([]*deploytest.Reply, len(requests))
	var group sync.WaitGroup
	for n := range requests {
		group.Go(func() { replies[n] = api.CommitMessage(requests[n]) })
	}
	group.Wait()
	for _, reply := range replies {
		if storedAt(t, reply).ThreadID != first.ThreadID {
			t.Error("a message of the conversation is in another thread")
		}
	}
	if storedAt(t, api.CommitMessage(said(3, true))).ThreadID == first.ThreadID {
		t.Error("a suspect message joined the thread")
	}

	reply := loggedIn(t).ListThreads(listOf(madeup.Account, "inbox"))
	reply.Answered()
	fits(t, "listThreads", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	var page threadPage
	reply.JSON(&page)
	found := 0
	for _, thread := range page.Threads {
		if thread.ID != first.ThreadID {
			continue
		}
		found++
		if len(thread.Types) != 1 || thread.Types[0].Count != 3 || thread.Subject != "Made up 0" || !thread.Unread {
			t.Error("the list doesn't show the thread as it is")
		}
	}
	if found != 1 {
		t.Errorf("the thread is %d times in the list", found)
	}
}

// inList says whether a list has a thread among its newest.
func inList(t *testing.T, list, thread string) bool {
	t.Helper()
	reply := loggedIn(t).ListThreads(listOf(madeup.Account, list))
	reply.Answered()
	fits(t, "listThreads", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status for %s is %d, not 200", list, reply.Status)
	}
	var page threadPage
	reply.JSON(&page)
	return slices.ContainsFunc(page.Threads, func(one listedThread) bool { return one.ID == thread })
}

// Cursors from before and after everything, as core would make them.
var (
	sinceTheEnd   = "999999999999999-" + strings.Repeat("a", 26)
	sinceTheStart = "000000000000000-" + strings.Repeat("a", 26)
)

func TestCoreListThreadsAPageAtATime(t *testing.T) {
	stored := storeMessage(t)
	pageOf := func(before string) threadPage {
		t.Helper()
		request := listOf(madeup.Account, "all")
		request.Query.Set("before", before)
		reply := loggedIn(t).ListThreads(request)
		reply.Answered()
		fits(t, "listThreads", reply)
		if reply.Status != http.StatusOK {
			t.Fatalf("the status is %d, not 200", reply.Status)
		}
		var page threadPage
		reply.JSON(&page)
		return page
	}
	first := pageOf(sinceTheEnd)
	if len(first.Threads) == 0 || first.Threads[0].ID != stored.ThreadID {
		t.Error("the page from the end doesn't start with the newest thread")
	}
	if page := pageOf(sinceTheStart); len(page.Threads) != 0 || page.More {
		t.Error("there is something older than everything")
	}
	if !first.More { // the account doesn't have enough threads yet
		return
	}
	for _, thread := range pageOf(first.Next).Threads {
		if slices.ContainsFunc(first.Threads, func(one listedThread) bool { return one.ID == thread.ID }) {
			t.Error("a thread is on both pages")
		}
	}
}

func TestCoreListThreadsWithABadCursor(t *testing.T) {
	beMember(t)
	request := listOf(madeup.Account, "inbox")
	request.Query.Set("before", "nonsense")
	reply := loggedIn(t).ListThreads(request)
	reply.Answered()
	fits(t, "listThreads", reply)
	wrongAt(t, reply, http.StatusBadRequest, "invalidRequest", "query", "before")
}

// The other made-up account is there, and the caller isn't a member of it.
func TestCoreListThreadsOfAnotherAccount(t *testing.T) {
	beMember(t)
	for _, account := range []string{madeup.OtherAccount, "madeup0"} {
		reply := loggedIn(t).ListThreads(listOf(account, "inbox"))
		reply.Answered()
		fits(t, "listThreads", reply)
		if reply.Status != http.StatusNotFound {
			t.Errorf("the status is %d, not 404", reply.Status)
		}
		if string(reply.Body) != `{"error":{"kind":"notFound"}}` {
			t.Error("the body is not exactly the error shape with the kind notFound")
		}
	}
}

func TestCoreListThreadsOfAnUnknownList(t *testing.T) {
	beMember(t)
	reply := loggedIn(t).ListThreads(listOf(madeup.Account, "nowhere"))
	reply.Answered()
	fits(t, "listThreads", reply)
	wrongAt(t, reply, http.StatusBadRequest, "invalidRequest", "query", "list")
}

func TestCoreListThreadsNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ListThreads(listOf(madeup.Account, "inbox"))
	})
}
