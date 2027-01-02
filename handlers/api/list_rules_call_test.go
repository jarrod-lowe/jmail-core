package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
)

func rulesOf(t *testing.T, w *threadstest.World, account string) apitest.Reply {
	t.Helper()
	reply := sendTo(t, newReader(t, w), getRules, map[string]string{"acct": account}, "", claims())
	apitest.Check(t, "listRules", reply)
	return reply
}

func TestListRules(t *testing.T) {
	w := threadstest.New(t, "a1")
	before := rulesOf(t, w, "a1")
	var got calls.AccountRules
	if err := json.Unmarshal([]byte(before.Body), &got); err != nil || before.Status != http.StatusOK {
		t.Fatalf("the reply is %d %s", before.Status, before.Body)
	}
	if len(got.Lists) != 4 || got.Lists[0].When != ownrules.Arrives || got.Lists[1].When != ownrules.Saved ||
		got.Lists[2].When != ownrules.TimeComes || got.Lists[3].When != ownrules.Moved {
		t.Fatalf("the lists are %+v", got.Lists)
	}
	all := slices.Concat(got.Lists[0].Rules, got.Lists[1].Rules, got.Lists[2].Rules, got.Lists[3].Rules)
	if len(all) != len(rules.Starting) || len(got.Lists[1].Rules) != 2 || len(got.Lists[2].Rules) != 1 || len(got.Lists[3].Rules) != 1 {
		t.Fatalf("there are %d rules", len(all))
	}
	for i, r := range all {
		of := rules.Starting[i]
		if string(r.Id) != of.ID || !r.Enabled || r.From == nil || *r.From != (calls.RuleSource{Id: r.Id, Rev: int64(of.Rev)}) || len(r.Steps) != len(of.Steps) {
			t.Errorf("rule %d is %+v", i, r)
		}
	}
	for i, r := range got.AfterEverything {
		if string(r.Id) != rules.After[i].ID || !r.Enabled || r.From != nil {
			t.Errorf("rule %d after everything is %+v", i, r)
		}
	}
	if len(got.AfterEverything) != len(rules.After) {
		t.Errorf("there are %d rules after everything", len(got.AfterEverything))
	}
	w.Store(saying("Hello", ""), nil)
	if after := rulesOf(t, w, "a1"); after != before {
		t.Error("once there is a copy, the reply is another")
	}
}

func TestListRulesOfItsOwn(t *testing.T) {
	w := threadstest.New(t, "a1")
	r := ownrules.Rule{
		ID: "r", When: ownrules.Arrives, Name: "<b>", Enabled: new(false),
		Steps: []ownrules.Step{{Run: "message", Args: map[string]any{"n": 1.5, "to": map[string]any{"id": "inbox"}}}, {If: []any{"message.from", "is", []any{"a"}}}, {Stop: true}},
	}
	items, err := ownrules.Items("a1", []ownrules.Rule{r})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		item[rows.Rev] = rows.Text("made-up")
		w.Put(item)
	}
	want := `{"enabled":false,"id":"r","name":"\u003cb\u003e","steps":[{"args":{"n":1.5,"to":{"id":"inbox"}},"run":"message"},` +
		`{"if":["message.from","is",["a"]]},{"stop":true}],"when":"message.arrives"}`
	if reply := rulesOf(t, w, "a1"); !strings.HasSuffix(reply.Body, `"lists":[{"rules":[`+want+`],"when":"message.arrives"},{"rules":[],"when":"message.saved"},{"rules":[],"when":"time.comes"},{"rules":[],"when":"thread.moved"}]}`) {
		t.Errorf("the reply is %s", reply.Body)
	}
	isReply(t, "another account", rulesOf(t, w, "a2"), http.StatusNotFound, noSuch)

	items, err = ownrules.Items("a1", nil)
	if err != nil {
		t.Fatal(err)
	}
	items[0][rows.Rev] = rows.Text("made-up")
	w.Put(items[0])
	if reply := rulesOf(t, w, "a1"); !strings.HasSuffix(reply.Body, `"lists":[{"rules":[],"when":"message.arrives"},{"rules":[],"when":"message.saved"},{"rules":[],"when":"time.comes"},{"rules":[],"when":"thread.moved"}]}`) {
		t.Errorf("with no rules, the reply is %s", reply.Body)
	}
}
