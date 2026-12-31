// These are the tests of createRule, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// They add one rule to the made-up account, which matches only mail that they send themselves, and take it away again. So the
// other tests can go by the starting rules meanwhile.
package smoke_test

import (
	"crypto/rand"
	"net/http"
	"slices"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// ourRule is always the same ID, so that a run deletes the rule that one before it left behind.
const ourRule = "made-up-by-the-smoke-tests"

func ref(name string) map[string]any { return map[string]any{"ref": name} }

// stepsFor are those of a rule that files mail with this subject.
func stepsFor(title, place string) []any {
	return []any{
		map[string]any{"run": "message", "args": map[string]any{"message": ref("trigger.message")}},
		map[string]any{"if": []any{"message.subject", "is", []any{title}}},
		map[string]any{"do": "moveThread", "args": map[string]any{"thread": ref("message.thread"), "place": map[string]any{"id": place}}},
	}
}

func adding(account, key, title, place string) smoke.CoreCreateRuleRequest {
	return smoke.CoreCreateRuleRequest{Acct: account, Header: http.Header{"Idempotency-Key": {key}}, Body: map[string]any{
		"id": ourRule, "when": "message.arrives", "name": "Made up", "steps": stepsFor(title, place), "position": map[string]any{"at": "last"},
	}}
}

func createRule(t *testing.T, request smoke.CoreCreateRuleRequest) *deploytest.Reply {
	t.Helper()
	reply := loggedIn(t).CreateRule(request)
	reply.Answered()
	fits(t, "createRule", reply)
	return reply
}

// ruleIDs are those of the account's rules, in order.
func ruleIDs(t *testing.T) (ids []string) {
	t.Helper()
	reply := loggedIn(t).ListRules(smoke.CoreListRulesRequest{Acct: madeup.Account})
	reply.Answered()
	fits(t, "listRules", reply)
	is(t, "list the rules", reply, http.StatusOK)
	var got struct {
		Lists []struct{ Rules []struct{ ID string } }
	}
	reply.JSON(&got)
	if len(got.Lists) != 1 {
		t.Fatalf("there are %d lists", len(got.Lists))
	}
	for _, r := range got.Lists[0].Rules {
		ids = append(ids, r.ID)
	}
	return ids
}

// withoutOurs deletes the rule, if it is there. A test defers it too, and doesn't leave it to Cleanup, as calls fail by then.
func withoutOurs(t *testing.T) {
	t.Helper()
	if reply := deleteRule(t, madeup.Account, ourRule); reply.Status != http.StatusOK && reply.Status != http.StatusNotFound {
		t.Errorf("delete the rule: the status is %d", reply.Status)
	}
}

// titled stores a message with this subject, which starts a thread.
func titled(t *testing.T, title string) committed {
	t.Helper()
	m := newMessage(t)
	m.uploadAll(t, "")
	request := m.request(madeup.Account, "d1")
	request.Body.(map[string]any)["title"] = title
	return storedAt(t, smoke.Core(t).CommitMessage(request))
}

// A rule of the account's own files its mail, and stops when it is turned off or deleted.
func TestCoreRulesOfItsOwn(t *testing.T) {
	beMember(t)
	beType(t)
	withoutOurs(t)
	defer withoutOurs(t)
	others := ruleIDs(t)
	title, key := "Made up "+rand.Text(), rand.Text()
	for range 2 { // the second is a repeat
		is(t, "add a rule", createRule(t, adding(madeup.Account, key, title, "archive")), http.StatusOK)
	}
	if ids := ruleIDs(t); !slices.Equal(ids, append(slices.Clone(others), ourRule)) {
		t.Errorf("the rules are %q", ids)
	}
	isPlaced(t, titled(t, title).ThreadID, "archive", ourRule, "")
	isPlaced(t, titled(t, title+" too").ThreadID, "inbox", "core", "")

	is(t, "change its steps", changeRule(t, madeup.Account, ourRule, map[string]any{"steps": stepsFor(title, "desk")}), http.StatusOK)
	isPlaced(t, titled(t, title).ThreadID, "desk", ourRule, "")

	if len(others) > 0 {
		before := map[string]any{"position": map[string]any{"before": others[0]}}
		is(t, "move it", changeRule(t, madeup.Account, ourRule, before), http.StatusOK)
		if ids := ruleIDs(t); !slices.Equal(ids, append([]string{ourRule}, others...)) {
			t.Errorf("the rules are %q", ids)
		}
	}
	off := map[string]any{"enabled": false, "position": map[string]any{"at": "last"}}
	is(t, "turn it off", changeRule(t, madeup.Account, ourRule, off), http.StatusOK)
	isPlaced(t, titled(t, title).ThreadID, "inbox", "core", "")

	is(t, "delete it", deleteRule(t, madeup.Account, ourRule), http.StatusOK)
	isNotFound(t, "delete it again", deleteRule(t, madeup.Account, ourRule))
	if ids := ruleIDs(t); !slices.Equal(ids, others) {
		t.Errorf("the rules are %q, and were %q", ids, others)
	}
}

func TestCoreCreateRuleSaysWhatIsWrong(t *testing.T) {
	beMember(t)
	withoutOurs(t)
	defer withoutOurs(t)
	reply := createRule(t, adding(madeup.Account, rand.Text(), "a", "nowhere"))
	is(t, "a place that isn't there", reply, http.StatusBadRequest)
	var got struct {
		Error struct {
			Fields []struct{ In, Name, Why string }
		}
	}
	reply.JSON(&got)
	if f := got.Error.Fields; len(f) != 1 || f[0].In != "body" || f[0].Name != "/steps/2/args/place" || f[0].Why != "notThere" {
		t.Errorf("the reply says %+v", f)
	}
	isNotFound(t, "another account", createRule(t, adding(madeup.OtherAccount, rand.Text(), "a", "archive")))
}

func TestCoreCreateRuleNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.CreateRule(adding(madeup.Account, rand.Text(), "a", "archive"))
	})
}
