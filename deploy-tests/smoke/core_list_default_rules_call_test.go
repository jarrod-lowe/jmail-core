// These are the tests of listDefaultRules, a call of the API core. The pipeline runs them against each environment after it
// has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// They delete a copy of a default rule from the made-up account, and put it back.
package smoke_test

import (
	"crypto/rand"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

type defaultList struct {
	When  string
	Rules []map[string]any
}

type defaultRules struct {
	Version string
	Lists   []defaultList
}

func listDefaultRules(t *testing.T) defaultRules {
	t.Helper()
	reply := loggedIn(t).ListDefaultRules(smoke.CoreListDefaultRulesRequest{})
	reply.Answered()
	fits(t, "listDefaultRules", reply)
	is(t, "list the default rules", reply, http.StatusOK)
	var got defaultRules
	reply.JSON(&got)
	return got
}

// This needs no made-up rows, and so no account.
func TestCoreListDefaultRules(t *testing.T) {
	got := listDefaultRules(t)
	if len(got.Lists) != 4 || got.Lists[0].When != "message.arrives" || got.Lists[1].When != "message.saved" ||
		got.Lists[2].When != "time.comes" || got.Lists[3].When != "thread.moved" {
		t.Fatal("the lists aren't those of the four events")
	}
	if len(got.Lists[0].Rules) == 0 || len(got.Lists[1].Rules) == 0 || len(got.Lists[2].Rules) == 0 || len(got.Lists[3].Rules) == 0 {
		t.Error("an event has no default rules")
	}
}

func TestCoreDefaultRulesHaveTheVersionThatStartupGives(t *testing.T) {
	beMember(t)
	if got, started := listDefaultRules(t).Version, startup(t).DefaultRules.Version; got == "" || got != started {
		t.Errorf("the version is %q, and %q in startup", got, started)
	}
}

// source says which default rule a rule is a copy of.
type source struct {
	ID     string
	Rev    float64
	Edited bool
}

// putBack adds a copy of a default rule, and gives its source.
func putBack(t *testing.T, r map[string]any, position map[string]any) source {
	t.Helper()
	body := maps.Clone(r)
	delete(body, "rev")
	body["from"], body["position"] = map[string]any{"id": r["id"], "rev": r["rev"]}, position
	reply := createRule(t, smoke.CoreCreateRuleRequest{
		Acct: madeup.Account, Header: http.Header{"Idempotency-Key": {rand.Text()}}, Body: body,
	})
	is(t, "put it back", reply, http.StatusOK)
	var got struct{ From *source }
	reply.JSON(&got)
	if got.From == nil {
		t.Fatal("it is no copy of a default rule")
	}
	return *got.From
}

func TestCoreADefaultRuleCanBePutBack(t *testing.T) {
	beMember(t)
	all := listDefaultRules(t).Lists[0].Rules
	i := slices.IndexFunc(all, func(r map[string]any) bool { return r["id"] == "back-again" })
	if i < 0 {
		t.Fatal("there is no such default rule any more, so this test needs another")
	}
	want := all[i]
	before := ruleIDs(t)
	at := slices.Index(before, "back-again")
	if at < 0 { // a run before this one stopped halfway
		putBack(t, want, map[string]any{"at": "last"})
		before = ruleIDs(t)
		at = slices.Index(before, "back-again")
	}
	position := map[string]any{"at": "first"}
	if at > 0 {
		position = map[string]any{"after": before[at-1]}
	}
	is(t, "delete it", deleteRule(t, madeup.Account, "back-again"), http.StatusOK)
	if from := putBack(t, want, position); from.ID != "back-again" || from.Rev != want["rev"] || from.Edited {
		t.Errorf("it is a copy of %+v", from)
	}
	if ids := ruleIDs(t); !slices.Equal(ids, before) {
		t.Errorf("the rules are %q, and were %q", ids, before)
	}
	old := changeRule(t, madeup.Account, "back-again", map[string]any{"from": map[string]any{"id": "back-again", "rev": want["rev"].(float64) + 1}})
	is(t, "a version that isn't there", old, http.StatusBadRequest)
}

func TestCoreListDefaultRulesNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.ListDefaultRules(smoke.CoreListDefaultRulesRequest{})
	})
}
