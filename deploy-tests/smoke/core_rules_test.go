// These are the tests of the rules for a message that arrives. The pipeline runs them against each environment after it has
// deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// Each run leaves a few small messages in the made-up account, as nothing may delete them yet.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

// arrives stores a message with these variables, whose keys are its own and that of the one that it answers.
func arrives(t *testing.T, own, answers string, at time.Time, variables map[string]any) committed {
	t.Helper()
	return arrivesFrom(t, madeup.Address, "yes", own, answers, at, variables)
}

// arrivesFrom is the same from this address, which may be verified.
func arrivesFrom(t *testing.T, from, verified, own, answers string, at time.Time, variables map[string]any) committed {
	t.Helper()
	m := newMessage(t)
	m.uploadAll(t, "")
	request := m.request(madeup.Account, "d1")
	joins := []string{}
	if answers != "" {
		joins = append(joins, answers)
	}
	body := request.Body.(map[string]any)
	body["sortAt"], body["variables"] = at.Format(time.RFC3339Nano), variables
	body["senderVerified"] = verified
	body["participants"] = []any{map[string]any{"role": "from", "address": map[string]any{"kind": madeup.AddressKind, "value": from}}}
	body["threading"] = map[string]any{"own": own, "joins": joins}
	return storedAt(t, smoke.Core(t).CommitMessage(request))
}

// isPlaced checks where a thread is, who put it there, and from where. Marking it unseen changes nothing, and gives that.
func isPlaced(t *testing.T, thread, place, by, from string) {
	t.Helper()
	reply := modifyThreads(t, madeup.Account, rand.Text(), map[string]any{"id": thread, "seen": false})
	var got modifiedThreads
	reply.JSON(&got)
	if reply.Status != http.StatusOK || len(got.Threads) != 1 || got.Threads[0].Thread == nil {
		t.Fatalf("the status is %d, or it isn't the thread", reply.Status)
	}
	now := got.Threads[0].Thread
	if now.Place != place || len(now.Labels) != 1 || now.Labels[0].By != by || now.Labels[0].From != from {
		t.Errorf("the thread is in %s, and not in %s, by %s, from %q", now.Place, place, by, from)
	}
}

// The done-when of step 5.3, on the real thing: new mail brings a thread back from where it was put.
func TestCoreRulesBringAThreadBack(t *testing.T) {
	beMember(t)
	beType(t)
	for _, c := range []struct {
		from          string
		automatic     bool
		to, by, moved string
	}{
		{"archive", false, "inbox", "back-again", "archive"},
		{"listen", false, "now", "answers", "listen"},
		{"listen", true, "listen", "you", "inbox"},
	} {
		prefix, sent := "made-up-"+rand.Text(), time.Now().UTC()
		first := arrives(t, prefix+"-1", "", sent, map[string]any{"suspect": false})
		isPlaced(t, first.ThreadID, "inbox", "core", "")
		move := map[string]any{"id": first.ThreadID, "place": c.from, "arrived": arrivedOf(t, first.ThreadID)}
		if reply := modifyThreads(t, madeup.Account, rand.Text(), move); reply.Status != http.StatusOK {
			t.Fatalf("the status of the move is %d, not 200", reply.Status)
		}
		answer := arrives(t, prefix+"-2", prefix+"-1", sent.Add(time.Second), map[string]any{"suspect": false, "automatic": c.automatic})
		if answer.ThreadID != first.ThreadID {
			t.Error("the answer is in another thread")
		}
		isPlaced(t, first.ThreadID, c.to, c.by, c.moved)
	}
}

func TestCoreRulesPutSuspectMailInSpam(t *testing.T) {
	beMember(t)
	beType(t)
	stored := arrives(t, "made-up-"+rand.Text(), "", time.Now().UTC(), map[string]any{"suspect": true})
	isPlaced(t, stored.ThreadID, "spam", "suspect-mail", "")
	if inList(t, "inbox", stored.ThreadID) || !inList(t, "spam", stored.ThreadID) {
		t.Error("the thread is in the inbox's list, or not in that of spam")
	}
}

// Half of the done-when of step 5.4: nobody's mail is hidden because somebody else's thread is in spam.
func TestCoreRulesKeepOnlyMoreOfTheSameInSpam(t *testing.T) {
	beMember(t)
	beType(t)
	prefix, sent, plain := "made-up-"+rand.Text(), time.Now().UTC(), map[string]any{"suspect": false}
	first := arrives(t, prefix+"-1", "", sent, plain)
	move := map[string]any{"id": first.ThreadID, "place": "spam", "arrived": arrivedOf(t, first.ThreadID)}
	if reply := modifyThreads(t, madeup.Account, rand.Text(), move); reply.Status != http.StatusOK {
		t.Fatalf("the status of the move is %d, not 200", reply.Status)
	}
	if again := arrives(t, prefix+"-2", prefix+"-1", sent.Add(time.Second), plain); again.ThreadID != first.ThreadID {
		t.Error("more from the same sender isn't in the thread in spam")
	}
	isPlaced(t, first.ThreadID, "spam", "you", "inbox")
	forged := arrivesFrom(t, madeup.Address, "no", prefix+"-3", prefix+"-1", sent.Add(2*time.Second), plain)
	other := arrivesFrom(t, "someone-else@madeup.example", "yes", prefix+"-4", prefix+"-1", sent.Add(3*time.Second), plain)
	for _, stored := range []committed{forged, other} {
		if stored.ThreadID == first.ThreadID {
			t.Error("mail that may be somebody else's is in the thread in spam")
		}
		isPlaced(t, stored.ThreadID, "inbox", "core", "")
	}
}

// The other half: a move that crosses mail doesn't hide it, even if that has an earlier time than what the person knew of.
func TestCoreRulesRunForWhatAMoveCrosses(t *testing.T) {
	beMember(t)
	beType(t)
	for _, c := range []struct {
		to        string
		late      time.Duration // when the mail that the person missed came, after the one that they knew of
		automatic bool
		in, by    string
		from      string
	}{
		{"archive", time.Second, false, "inbox", "back-again", "archive"},
		{"archive", -time.Hour, false, "inbox", "back-again", "archive"},
		{"desk", 0, false, "now", "answers", "desk"},
		{"desk", time.Second, true, "desk", "you", "inbox"},
	} {
		prefix, sent := "made-up-"+rand.Text(), time.Now().UTC()
		first := arrives(t, prefix+"-1", "", sent, map[string]any{"suspect": false})
		known := arrivedOf(t, first.ThreadID)
		if known != 1 {
			t.Errorf("the thread's number is %d, not 1", known)
		}
		seen := map[string]any{"id": first.ThreadID, "seen": true, "arrived": known}
		isNow(t, modifyThreads(t, madeup.Account, rand.Text(), seen), false)

		next := arrives(t, prefix+"-2", prefix+"-1", sent.Add(c.late), map[string]any{"suspect": false, "automatic": c.automatic})
		if next.ThreadID != first.ThreadID {
			t.Fatal("the answer is in another thread")
		}
		// The new mail makes the thread unseen, whatever its time. Marking what they knew of as seen again doesn't change that.
		isNow(t, modifyThreads(t, madeup.Account, rand.Text(), seen), true)

		trash := modifyThreads(t, madeup.Account, rand.Text(), map[string]any{"id": first.ThreadID, "place": "trash", "arrived": known})
		var got modifiedThreads
		trash.JSON(&got)
		if trash.Status != http.StatusOK || len(got.Threads) != 1 || got.Threads[0].Problem != "conflict" {
			t.Errorf("to trash: the status is %d, or it isn't refused", trash.Status)
		}
		isNow(t, modifyThreads(t, madeup.Account, rand.Text(), map[string]any{"id": first.ThreadID, "place": c.to, "arrived": known}), true)
		isPlaced(t, first.ThreadID, c.in, c.by, c.from)
		if now := arrivedOf(t, first.ThreadID); now != 2 {
			t.Errorf("the thread's number is %d, not 2", now)
		}
	}
}

// The made-up account can be from before this rule, and then takes it as any other would, which brings the label.
func TestCoreRulesPutBlockedSendersInSpam(t *testing.T) {
	beMember(t)
	beType(t)
	const id = "blocked-senders"
	all := listDefaultRules(t).Lists[0].Rules
	i := slices.IndexFunc(all, func(r map[string]any) bool { return r["id"] == id })
	if i < 0 {
		t.Fatal("there is no such default rule")
	}
	if !slices.Contains(ruleIDs(t), id) {
		putBack(t, all[i], map[string]any{"at": "first"})
	}
	withoutOurContacts(t)
	defer withoutOurContacts(t)
	domain, sent, plain := strings.ToLower(rand.Text())+".example", time.Now().UTC(), map[string]any{"suspect": false}
	isPlaced(t, arrivesFrom(t, "a@mail."+domain, "no", "made-up-"+rand.Text(), "", sent, plain).ThreadID, "inbox", "core", "")
	label := all[i]["steps"].([]any)[2].(map[string]any)["if"].([]any)[2].([]any)[0].(map[string]any)["id"].(string)
	is(t, "block a domain", createContact(t, madeup.Account, rand.Text(), ourContacts+"blocked", []string{label}, "@"+domain), http.StatusOK)
	isPlaced(t, arrivesFrom(t, "a@mail."+domain, "no", "made-up-"+rand.Text(), "", sent, plain).ThreadID, "spam", id, "")
}
