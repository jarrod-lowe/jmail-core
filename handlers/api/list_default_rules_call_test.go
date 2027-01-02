package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
)

func defaultRules(t *testing.T, caller *member) calls.DefaultRules {
	t.Helper()
	reply := send(t, caller, getDefaults, claims())
	apitest.Check(t, "listDefaultRules", reply)
	var got calls.DefaultRules
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || reply.Status != http.StatusOK {
		t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
	}
	return got
}

// They are what an account with no copy has, and anybody with a login gets them.
func TestListDefaultRules(t *testing.T) {
	got := defaultRules(t, &member{t: t})
	var account calls.AccountRules
	if err := json.Unmarshal([]byte(rulesOf(t, threadstest.New(t, "a1"), "a1").Body), &account); err != nil {
		t.Fatal(err)
	}
	if len(got.Lists) != len(account.Lists) || len(slices.Concat(got.Lists[0].Rules, got.Lists[1].Rules, got.Lists[2].Rules, got.Lists[3].Rules)) != len(rules.Starting) {
		t.Fatalf("the lists are %+v", got.Lists)
	}
	for i, list := range account.Lists {
		if got.Lists[i].When != list.When {
			t.Errorf("list %d is for %s", i, got.Lists[i].When)
		}
		for j, r := range list.Rules {
			want := calls.DefaultRule{Id: r.From.Id, Rev: r.From.Rev, When: r.When, Name: r.Name, Description: r.Description, Steps: r.Steps}
			if !reflect.DeepEqual(got.Lists[i].Rules[j], want) {
				t.Errorf("rule %d is %+v", j, got.Lists[i].Rules[j])
			}
		}
	}
}

func TestDefaultRulesHaveTheVersionThatStartupGives(t *testing.T) {
	caller := &member{t: t, accounts: []string{"a1"}, types: twoTypes(t)}
	var startup calls.Startup
	if err := json.Unmarshal([]byte(send(t, caller, getStartup, claims()).Body), &startup); err != nil {
		t.Fatal(err)
	}
	if got := defaultRules(t, caller).Version; got == "" || got != startup.DefaultRules.Version {
		t.Errorf("the version is %q, and %q in startup", got, startup.DefaultRules.Version)
	}
}

func TestARuleFromADefaultOne(t *testing.T) {
	w := threadstest.New(t, "a1")
	from := func(source string) string {
		return strings.Replace(aRule("mine", `{"at":"last"}`), `"id"`, `"from":`+source+`,"id"`, 1)
	}
	for name, c := range map[string]struct{ route, rule, key, body, want string }{
		"no such rule":     {postRule, "", "k", from(`{"id":"z","rev":1}`), `[{"in":"body","name":"/from/id","why":"notThere"}]`},
		"another version":  {patchRule, "join", "", `{"from":{"id":"join","rev":9}}`, `[{"in":"body","name":"/from/rev","why":"notCurrent"}]`},
		"no version":       {patchRule, "join", "", `{"from":{"id":"join"}}`, `/from/rev"`},
		"saying it is not": {patchRule, "join", "", `{"from":{"id":"join","rev":1,"edited":false}}`, `/from"`},
	} {
		reply := ruleCall(t, w, c.route, c.rule, c.key, c.body)
		if reply.Status != http.StatusBadRequest || !strings.Contains(reply.Body, c.want) {
			t.Errorf("%s: the reply is %d %s", name, reply.Status, reply.Body)
		}
	}
	if reply := ruleCall(t, w, postRule, "", "k", from(`{"id":"join","rev":1}`)); !strings.Contains(reply.Body, `"from":{"edited":true,"id":"join","rev":1}`) {
		t.Errorf("a rule with other steps is %d %s", reply.Status, reply.Body)
	}
	reply := ruleCall(t, w, patchRule, "mine", "", `{"from":{"id":"answers","rev":1}}`)
	if reply.Status != http.StatusOK || !strings.Contains(reply.Body, `"from":{"edited":true,"id":"answers","rev":1}`) {
		t.Errorf("a change of only that gives %d %s", reply.Status, reply.Body)
	}
}

// An account from before there was a rule "GitHub" adds it just below "Suspect mail", as the list of default rules has it.
func TestAddingADefaultRuleThatIsNew(t *testing.T) {
	w := threadstest.New(t, "a1")
	if reply := ruleCall(t, w, removeRule, "github", "", ""); reply.Status != http.StatusOK { // so the account has a copy without it
		t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
	}
	var wanted calls.DefaultRule
	for _, r := range defaultRules(t, &member{t: t}).Lists[0].Rules {
		if r.Id == "github" {
			wanted = r
		}
	}
	body, err := json.Marshal(map[string]any{
		"id": wanted.Id, "when": wanted.When, "name": wanted.Name, "description": wanted.Description, "steps": wanted.Steps,
		"from": map[string]any{"id": wanted.Id, "rev": wanted.Rev}, "position": map[string]any{"after": "suspect-mail"},
	})
	if err != nil {
		t.Fatal(err)
	}
	reply := ruleCall(t, w, postRule, "", "k", string(body))
	if reply.Status != http.StatusOK || !strings.Contains(reply.Body, `"from":{"edited":false,"id":"github","rev":1}`) {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
	if got := order(t, w); got != "suspect-mail github blocked-senders replies-to-you more-spam join answers back-again" {
		t.Errorf("the rules are %s", got)
	}
}
