// These are the tests of listThreads, a call of the API core, and of what startup says of the same lists. The pipeline
// runs them against each environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Nothing else changes the made-up account while they run, so they can compare its totals.
package smoke_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

type threadPage struct {
	Threads []struct {
		ID      string `json:"id"`
		Subject string `json:"subject"`
		Unread  bool   `json:"unread"`
		Place   string `json:"place"`
	} `json:"threads"`
}

type startupReply struct {
	User struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"user"`
	Accounts []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Language string `json:"language"`
		Totals   struct {
			Inbox struct{ Total, Unread int } `json:"inbox"`
		} `json:"totals"`
		Inbox threadPage `json:"inbox"`
	} `json:"accounts"`
	Types []messageType `json:"types"`
	Words struct {
		Version   string   `json:"version"`
		Languages []string `json:"languages"`
	} `json:"words"`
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

// startup gives the reply, which must name the made-up user, and only the first made-up account. What is in it is never
// shown, as anyone can read the pipeline's log.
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
	if len(got.Accounts) != 1 || got.Accounts[0].ID != madeup.Account || got.Accounts[0].Name != madeup.AccountName ||
		got.Accounts[0].Language != madeup.Language {
		t.Fatal("startup doesn't give exactly the first made-up account")
	}
	return got
}

func TestCoreListThreadsHasANewMessageFirst(t *testing.T) {
	beType(t)
	before := startup(t).Accounts[0].Totals.Inbox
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
	reply := loggedIn(t).ListThreads(listOf(madeup.Account, "no-such-list"))
	reply.Answered()
	fits(t, "listThreads", reply)
	if reply.Status != http.StatusBadRequest {
		t.Errorf("the status is %d, not 400", reply.Status)
	}
}

func TestCoreListThreadsNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ListThreads(listOf(madeup.Account, "inbox"))
	})
}
