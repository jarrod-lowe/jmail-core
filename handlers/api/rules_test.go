package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// ruleCall makes one of the calls that change a rule, as the member of a world's account.
func ruleCall(t *testing.T, w *threadstest.World, route, rule, key, body string) apitest.Reply {
	t.Helper()
	return ruleCallAs(t, newReader(t, w), "a1", route, rule, key, body)
}

func ruleCallAs(t *testing.T, caller limits.Limits, account, route, rule, key, body string) apitest.Reply {
	t.Helper()
	path, headers := map[string]string{"acct": account}, map[string]string{}
	if rule != "" {
		path["rule"] = rule
	}
	if key != "" {
		headers["idempotency-key"] = key
	}
	reply := sendHeaders(t, caller, route, path, "", body, claims(), headers)
	apitest.Check(t, map[string]string{postRule: "createRule", patchRule: "changeRule", removeRule: "deleteRule"}[route], reply)
	return reply
}

const someSteps = `[{"run":"message","args":{"message":{"ref":"trigger.message"}}},{"if":["message.subject","contains",["<b>"]]},{"stop":true}]`

// aRule is the body of a request for a rule with this ID.
func aRule(id, position string) string {
	return fmt.Sprintf(`{"id":%q,"when":"message.arrives","name":"Mine","steps":%s,"position":%s}`, id, someSteps, position)
}

// order gives the IDs of the rules, and which have a problem.
func order(t *testing.T, w *threadstest.World) string {
	t.Helper()
	var got calls.AccountRules
	if err := json.Unmarshal([]byte(rulesOf(t, w, "a1").Body), &got); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range got.Lists[0].Rules {
		id := string(r.Id)
		if r.Problem != nil {
			id += ":" + *r.Problem
		}
		ids = append(ids, id)
	}
	return strings.Join(ids, " ")
}

func TestRules(t *testing.T) {
	w := threadstest.New(t, "a1")
	shown := func(enabled bool) string {
		return fmt.Sprintf(`{"enabled":%t,"id":"mine","name":"Mine","steps":[{"args":{"message":{"ref":"trigger.message"}},"run":"message"},`+
			`{"if":["message.subject","contains",["\u003cb\u003e"]]},{"stop":true}],"when":"message.arrives"}`, enabled)
	}
	for range 2 { // the second is a repeat
		isReply(t, "added", ruleCall(t, w, postRule, "", "k1", aRule("mine", `{"before":"join"}`)), http.StatusOK, shown(true))
	}
	if got := order(t, w); got != "suspect-mail github blocked-senders replies-to-you more-spam mine join answers back-again" {
		t.Errorf("the rules are %s", got)
	}
	isReply(t, "a key of another request", ruleCall(t, w, postRule, "", "k1", aRule("mine", `{"after":"join"}`)),
		http.StatusConflict, `{"error":{"fields":[{"in":"header","name":"Idempotency-Key"}],"kind":"conflict"}}`)
	isReply(t, "an ID that is taken", ruleCall(t, w, postRule, "", "k2", aRule("mine", `{"at":"last"}`)),
		http.StatusConflict, `{"error":{"fields":[{"in":"body","name":"/id","why":"taken"}],"kind":"conflict"}}`)

	isReply(t, "moved and off", ruleCall(t, w, patchRule, "mine", "", `{"enabled":false,"position":{"after":"back-again"}}`), http.StatusOK, shown(false))
	for route, body := range map[string]string{patchRule: `{"enabled":true}`, removeRule: ""} {
		isReply(t, "a rule after everything", ruleCall(t, w, route, "no-place", "", body), http.StatusNotFound, noSuch)
	}
	isReply(t, "deleted", ruleCall(t, w, removeRule, "mine", "", ""), http.StatusOK, shown(false))
	isReply(t, "deleted again", ruleCall(t, w, removeRule, "mine", "", ""), http.StatusNotFound, noSuch)
	isReply(t, "a repeat after that", ruleCall(t, w, postRule, "", "k1", aRule("mine", `{"before":"join"}`)), http.StatusNotFound, noSuch)

	var got calls.Rule
	reply := ruleCall(t, w, patchRule, "join", "", `{"name":"J","description":"Why","steps":`+someSteps+`,"position":{"at":"first"}}`)
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || got.Name != "J" || got.Description == nil || !got.From.Edited || len(got.Steps) != 3 {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
	if reply := ruleCall(t, w, patchRule, "join", "", `{"description":""}`); strings.Contains(reply.Body, "description") {
		t.Errorf("without its description, it is %s", reply.Body)
	}
	if got := order(t, w); got != "join suspect-mail github blocked-senders replies-to-you more-spam answers back-again" {
		t.Errorf("the rules are %s", got)
	}
}

// A rule can use what a type of message says of its own, for as long as the type says it. One that is there stays when it stops.
func TestRulesWithATypesVariables(t *testing.T) {
	w := threadstest.New(t, "a1")
	body := strings.Replace(aRule("mine", `{"at":"first"}`), `"steps":[`, `"steps":[{"run":"madeup","args":{"message":{"ref":"trigger.message"}}},`+
		`{"if":["madeup.scan","is",["unsure"]]},`, 1)
	with := newReader(t, w)
	with.types = typesAre(t, madeuptype.WithVariables("madeup"))
	refused := `{"error":{"fields":[{"in":"body","name":"/steps/0/run","why":"unknownModule"}],"kind":"invalidRequest"}}`
	isReply(t, "with no such type", ruleCall(t, w, postRule, "", "k1", body), http.StatusBadRequest, refused)
	if reply := ruleCallAs(t, with, "a1", postRule, "", "k1", body); reply.Status != http.StatusOK {
		t.Fatalf("with the type, the reply is %d %s", reply.Status, reply.Body)
	}
	isReply(t, "a value that it doesn't have", ruleCallAs(t, with, "a1", postRule, "", "k2", strings.Replace(body, "unsure", "fine", 1)),
		http.StatusBadRequest, `{"error":{"fields":[{"in":"body","name":"/steps/1/if/2/0","why":"notThere"}],"kind":"invalidRequest"}}`)
	if got := order(t, w); !strings.HasPrefix(got, "mine suspect-mail ") {
		t.Errorf("when the type has stopped, the rules are %s", got)
	}

	// Without the type it can be called something else and turned off, but turning a rule on checks all of it.
	if reply := ruleCall(t, w, patchRule, "mine", "", `{"name":"B","enabled":false}`); reply.Status != http.StatusOK {
		t.Errorf("another name gives %d %s", reply.Status, reply.Body)
	}
	isReply(t, "turned on with no such type", ruleCall(t, w, patchRule, "mine", "", `{"enabled":true}`), http.StatusBadRequest, refused)
	if reply := ruleCallAs(t, with, "a1", patchRule, "mine", "", `{"enabled":true}`); !strings.Contains(reply.Body, `"enabled":true`) {
		t.Errorf("turned on with the type, the reply is %d %s", reply.Status, reply.Body)
	}
}

func TestRulesSayWhatIsWrong(t *testing.T) {
	w := threadstest.New(t, "a1")
	where := `,"position":{"at":"last"}}`
	with := func(steps string) string {
		return `{"id":"a","when":"message.arrives","name":"A","steps":[` + steps + `]` + where
	}
	for name, c := range map[string]struct{ route, key, body, want string }{
		"all at once": {postRule, "k", `{"id":"core","when":"message.arrives","name":" ","steps":[{"do":"moveThread","args":{"thread":{"id":"a"},"to":1}}],"position":{"after":"z"}}`,
			`[{"in":"body","name":"/id","why":"reserved"},{"in":"body","name":"/name","why":"empty"},` +
				`{"in":"body","name":"/steps/0/args/thread","why":"malformed"},{"in":"body","name":"/steps/0/args/to","why":"unknownArgument"},` +
				`{"in":"body","name":"/steps/0/args/place","why":"missing"},{"in":"body","name":"/position/after","why":"notThere"}]`},
		"another event": {postRule, "k", strings.Replace(with(`{"stop":true}`), "message.arrives", "message.sent", 1), `[{"in":"body","name":"/when","why":"unknownEvent"}]`},
		"a change":      {patchRule, "", `{"steps":[{"run":"spam"}]}`, `[{"in":"body","name":"/steps/0/run","why":"unknownModule"}]`},

		// These aren't what the document says, so they have no reason.
		"a number that is too great": {postRule, "k", with(`{"if":["a.b","is",[1e999]]}`), `"invalidRequest"`},
		"no key":                     {postRule, "", with(`{"stop":true}`), `"Idempotency-Key"`},
		"no position":                {postRule, "k", `{"id":"a","when":"message.arrives","name":"A","steps":[{"stop":true}]}`, `/position"`},
		"two positions":              {postRule, "k", strings.Replace(aRule("a", `{"at":"last"}`), `"at"`, `"before":"join","at"`, 1), `/position"`},
		"nowhere":                    {postRule, "k", aRule("a", `{}`), `/position"`},
		"in the middle":              {postRule, "k", aRule("a", `{"at":"middle"}`), `/position/at"`},
		"no steps":                   {postRule, "k", with(""), `/steps"`},
		"another name for it":        {postRule, "k", with(`{"run":"message","as":"m","args":{"message":{"ref":"trigger.message"}}}`), `"/steps/0"`},
		"from":                       {postRule, "k", strings.Replace(with(`{"stop":true}`), `"id"`, `"from":{"id":"join","rev":1,"edited":false},"id"`, 1), `/from"`},
		"no change":                  {patchRule, "", `{}`, `"in":"body"`},
		"another ID":                 {patchRule, "", `{"id":"b"}`, `"name":""`},
		"no name":                    {patchRule, "", `{"name":""}`, `/name"`},
	} {
		rule := ""
		if c.route == patchRule {
			rule = "join"
		}
		reply := ruleCall(t, w, c.route, rule, c.key, c.body)
		if reply.Status != http.StatusBadRequest || !strings.Contains(reply.Body, c.want) {
			t.Errorf("%s: the reply is %d %s", name, reply.Status, reply.Body)
		}
	}
	if got := order(t, w); got != "suspect-mail github blocked-senders replies-to-you more-spam join answers back-again" {
		t.Errorf("the rules are %s", got)
	}
}

func TestARuleWithADeletedLabelSaysSo(t *testing.T) {
	w := threadstest.New(t, "a1")
	label := newLabel(t, w, "k1", "Travel")
	names := strings.Replace(aRule("mine", `{"at":"first"}`), `{"stop":true}`, `{"run":"thread","args":{"thread":{"ref":"message.thread"}}},`+
		`{"if":["thread.labels","contains",[{"id":"`+label+`"}]]}`, 1)
	if reply := ruleCall(t, w, postRule, "", "k2", names); reply.Status != http.StatusOK || strings.Contains(reply.Body, "problem") {
		t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
	}
	labelCall(t, w, removeLabel, label, "", "")
	if got := order(t, w); !strings.HasPrefix(got, "mine:labelDeleted suspect-mail ") {
		t.Errorf("the rules are %s", got)
	}
	for _, reply := range []apitest.Reply{
		ruleCall(t, w, postRule, "", "k2", names), ruleCall(t, w, patchRule, "mine", "", `{"name":"B"}`), ruleCall(t, w, removeRule, "mine", "", ""),
	} {
		if !strings.Contains(reply.Body, `"problem":"labelDeleted"`) {
			t.Errorf("the reply is %d %s", reply.Status, reply.Body)
		}
	}
}

// Whatever may not be, for each of the three calls.
func TestRulesOfOthers(t *testing.T) {
	w := threadstest.New(t, "a1")
	before := order(t, w)
	nobody := &reader{&member{t: t, accounts: []string{"a1"}, noUser: true}, w}
	for route, r := range map[string]struct{ rule, key, body string }{
		postRule: {"", "k", aRule("mine", `{"at":"last"}`)}, patchRule: {"join", "", `{"enabled":false}`}, removeRule: {"join", "", ""},
	} {
		isReply(t, "another account: "+route, ruleCallAs(t, newReader(t, w), "a2", route, r.rule, r.key, r.body), http.StatusNotFound, noSuch)
		isReply(t, "nobody's login: "+route, ruleCallAs(t, nobody, "a1", route, r.rule, r.key, r.body), http.StatusForbidden, `{"error":{"kind":"forbidden"}}`)
	}
	if got := order(t, w); got != before {
		t.Errorf("the rules are %s", got)
	}
}

func TestTheMostRulesOfAnAccount(t *testing.T) {
	w := threadstest.New(t, "a1")
	for i := range 200 - len(rules.Starting) {
		if reply := ruleCall(t, w, postRule, "", fmt.Sprint(i), aRule(fmt.Sprint("r", i), `{"at":"last"}`)); reply.Status != http.StatusOK {
			t.Fatalf("rule %d gives %d %s", i, reply.Status, reply.Body)
		}
	}
	isReply(t, "one more", ruleCall(t, w, postRule, "", "more", aRule("more", `{"at":"last"}`)), http.StatusConflict, `{"error":{"kind":"overQuota"}}`)
	if ids := strings.Fields(order(t, w)); len(ids) != 196 || slices.Contains(ids, "more") { // and those for what is saved, when time comes and a thread moves
		t.Errorf("there are %d rules", len(ids))
	}
}
