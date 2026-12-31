package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit/committest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// operations are the calls for labels, by their routes.
var operations = map[string]string{
	getLabels: "listLabels", postLabel: "createLabel", patchLabel: "renameLabel", removeLabel: "deleteLabel", postRestore: "restoreLabel",
}

// labelCall makes one of the calls for labels, as the member of a world's account.
func labelCall(t *testing.T, w *threadstest.World, route, label, key, body string) apitest.Reply {
	t.Helper()
	return labelCallAs(t, newReader(t, w), "a1", route, label, key, body)
}

func labelCallAs(t *testing.T, caller limits.Limits, account, route, label, key, body string) apitest.Reply {
	t.Helper()
	path, headers := map[string]string{"acct": account}, map[string]string{}
	if label != "" {
		path["label"] = label
	}
	if key != "" {
		headers["idempotency-key"] = key
	}
	reply := sendHeaders(t, caller, route, path, "", body, claims(), headers)
	apitest.Check(t, operations[route], reply)
	return reply
}

// newLabel makes a label, and gives its ID.
func newLabel(t *testing.T, w *threadstest.World, key, name string) string {
	t.Helper()
	return string(labelIn(t, labelCall(t, w, postLabel, "", key, `{"name":"`+name+`"}`)).Id)
}

func labelIn(t *testing.T, reply apitest.Reply) calls.Label {
	t.Helper()
	var got calls.Label
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || reply.Status != http.StatusOK {
		t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
	}
	return got
}

func isReply(t *testing.T, what string, reply apitest.Reply, status int, body string) {
	t.Helper()
	if reply.Status != status || reply.Body != body {
		t.Errorf("%s: the reply is %d %s, not %d %s", what, reply.Status, reply.Body, status, body)
	}
}

const (
	nameTaken = `{"error":{"fields":[{"in":"body","name":"/name"}],"kind":"conflict"}}`
	badName   = `{"error":{"fields":[{"in":"body","name":"/name"}],"kind":"invalidRequest"}}`
	noSuch    = `{"error":{"kind":"notFound"}}`
)

func TestLabels(t *testing.T) {
	w := threadstest.New(t, "a1")
	isReply(t, "no labels", labelCall(t, w, getLabels, "", "", ""), http.StatusOK, `{"labels":[]}`)
	made := labelCall(t, w, postLabel, "", "k1", `{"name":" travel "}`)
	id := string(labelIn(t, made).Id)
	travel := func(name string) string { return fmt.Sprintf(`{"id":%q,"name":%q,"total":0,"unread":0}`, id, name) }
	isReply(t, "made", made, http.StatusOK, travel("travel"))
	isReply(t, "a repeat", labelCall(t, w, postLabel, "", "k1", `{"name":"travel"}`), http.StatusOK, travel("travel"))
	shops := newLabel(t, w, "k2", "Shops")
	other := fmt.Sprintf(`{"id":%q,"name":"Shops","total":0,"unread":0}`, shops)
	isReply(t, "both", labelCall(t, w, getLabels, "", "", ""), http.StatusOK, `{"labels":[`+other+`,`+travel("travel")+`]}`)

	isReply(t, "a key of another request", labelCall(t, w, postLabel, "", "k1", `{"name":"other"}`),
		http.StatusConflict, `{"error":{"fields":[{"in":"header","name":"Idempotency-Key"}],"kind":"conflict"}}`)
	isReply(t, "made again", labelCall(t, w, postLabel, "", "k3", `{"name":"SHOPS"}`), http.StatusConflict, nameTaken)
	isReply(t, "renamed to another's", labelCall(t, w, patchLabel, id, "", `{"name":"shops"}`), http.StatusConflict, nameTaken)
	isReply(t, "renamed", labelCall(t, w, patchLabel, id, "", `{"name":"Trips"}`), http.StatusOK, travel("Trips"))

	for range 2 {
		isReply(t, "deleted", labelCall(t, w, removeLabel, id, "", ""), http.StatusNoContent, "")
	}
	isReply(t, "without the deleted one", labelCall(t, w, getLabels, "", "", ""), http.StatusOK, `{"labels":[`+other+`]}`)
	isReply(t, "renamed when deleted", labelCall(t, w, patchLabel, id, "", `{"name":"x"}`), http.StatusNotFound, noSuch)
	if again := labelIn(t, labelCall(t, w, postLabel, "", "k1", `{"name":"travel"}`)); string(again.Id) != id || again.Deleted == nil {
		t.Errorf("a repeat after it was deleted gives %+v", again)
	}

	labelCall(t, w, patchLabel, shops, "", `{"name":"trips"}`)
	isReply(t, "restored when its name has gone", labelCall(t, w, postRestore, "", "", `{"id":"`+id+`"}`), http.StatusConflict, nameTaken)
	for range 2 {
		isReply(t, "restored", labelCall(t, w, postRestore, "", "", `{"id":"`+id+`","name":"Travel"}`), http.StatusOK, travel("Travel"))
	}
}

// Nothing puts a label on a thread yet, so this uses a list that has some: a label's counts are those of its list.
func TestLabelsHaveTheCountsOfTheirLists(t *testing.T) {
	reply := send(t, &member{t: t, accounts: []string{"a1"}}, getLabels, claims())
	apitest.Check(t, "listLabels", reply)
	want := `{"labels":[{"id":"lb_zzzzzzzzzzzzzzzzzzzzzzzzzz","name":"Shops","total":3,"unread":2},{"id":"` + travel + `","name":"travel","total":3,"unread":2}]}`
	isReply(t, "two labels", reply, http.StatusOK, want)
}

func TestLabelsRefuseWhatIsWrong(t *testing.T) {
	w := threadstest.New(t, "a1")
	id := newLabel(t, w, "k1", "Travel")
	long := strings.Repeat("a", 61)
	for name, tc := range map[string]struct{ route, label, key, body, want string }{
		"make with no key":      {postLabel, "", "", `{"name":"x"}`, `{"in":"header","name":"Idempotency-Key"}`},
		"make with no name":     {postLabel, "", "k", `{}`, `"in":"body"`},
		"make with more":        {postLabel, "", "k", `{"name":"x","colour":"red"}`, `"in":"body"`},
		"make with only space":  {postLabel, "", "k", `{"name":" "}`, badName},
		"make with too long":    {postLabel, "", "k", `{"name":"` + long + `"}`, badName},
		"make with a control":   {postLabel, "", "k", `{"name":"a\u0000"}`, badName},
		"rename to nothing":     {patchLabel, id, "", `{"name":""}`, `"/name"`},
		"rename to only space":  {patchLabel, id, "", `{"name":" "}`, badName},
		"rename one of core's":  {patchLabel, "inbox", "", `{"name":"x"}`, `{"in":"path","name":"label"}`},
		"rename the row beside": {patchLabel, "META", "", `{"name":"x"}`, `{"in":"path","name":"label"}`},
		"delete one of core's":  {removeLabel, "inbox", "", "", `{"in":"path","name":"label"}`},
		"restore one of core's": {postRestore, "", "", `{"id":"inbox"}`, `"/id"`},
		"restore with no ID":    {postRestore, "", "", `{"name":"x"}`, `"in":"body"`},
		"restore as only space": {postRestore, "", "", `{"id":"` + id + `","name":" "}`, badName},
	} {
		if reply := labelCall(t, w, tc.route, tc.label, tc.key, tc.body); reply.Status != http.StatusBadRequest || !strings.Contains(reply.Body, tc.want) {
			t.Errorf("%s: the reply is %d %s", name, reply.Status, reply.Body)
		}
	}
	isReply(t, "rename no label", labelCall(t, w, patchLabel, travel, "", `{"name":"x"}`), http.StatusNotFound, noSuch)
	isReply(t, "delete no label", labelCall(t, w, removeLabel, travel, "", ""), http.StatusNotFound, noSuch)
	isReply(t, "restore no label", labelCall(t, w, postRestore, "", "", `{"id":"`+travel+`"}`), http.StatusNotFound, noSuch)
}

func TestTheMostLabelsOfAnAccount(t *testing.T) {
	w := threadstest.New(t, "a1")
	fill := ownlabels.New(dynamodb.NewFromConfig(w.Config), threadstest.Table, "a1", "u1", commit.Nobody) // which is much faster
	for i := range 200 {
		if _, err := fill.Create(t.Context(), fmt.Sprint(i), fmt.Sprint("label ", i)); err != nil {
			t.Fatal(err)
		}
	}
	isReply(t, "one more", labelCall(t, w, postLabel, "", "more", `{"name":"more"}`), http.StatusConflict, `{"error":{"kind":"overQuota"}}`)
	var got calls.LabelList
	if err := json.Unmarshal([]byte(labelCall(t, w, getLabels, "", "", "").Body), &got); err != nil || len(got.Labels) != 200 {
		t.Errorf("there are %d labels, with the error %v", len(got.Labels), err)
	}
}

// each is a request of each call that would work.
func each(id string) map[string]struct{ label, key, body string } {
	return map[string]struct{ label, key, body string }{
		getLabels: {}, postLabel: {"", "new", `{"name":"New"}`}, patchLabel: {id, "", `{"name":"New"}`}, removeLabel: {id, "", ""},
		postRestore: {"", "", `{"id":"` + id + `"}`},
	}
}

func TestLabelsOfAnotherAccount(t *testing.T) {
	w := threadstest.New(t, "a1")
	for route, r := range each(newLabel(t, w, "k1", "Travel")) {
		isReply(t, route, labelCallAs(t, newReader(t, w), "a2", route, r.label, r.key, r.body), http.StatusNotFound, noSuch)
	}
}

// Listing asks only for the account, as listing threads does. A change needs a user, for the log.
func TestLabelsOfALoginThatIsNobodys(t *testing.T) {
	w := threadstest.New(t, "a1")
	for route, r := range each(newLabel(t, w, "k1", "Travel")) {
		if route == getLabels {
			continue
		}
		caller := &reader{&member{t: t, accounts: []string{"a1"}, noUser: true}, w}
		isReply(t, route, labelCallAs(t, caller, "a1", route, r.label, r.key, r.body), http.StatusForbidden, `{"error":{"kind":"forbidden"}}`)
	}
	if list := labelCall(t, w, getLabels, "", "", "").Body; !strings.Contains(list, `"Travel"`) || strings.Contains(list, `"New"`) {
		t.Error("the labels changed")
	}
}

// It isn't a failure of core's. This takes a second, so it tries only the call whose 409 no other test has.
func TestLabelsThatLoseToOtherChanges(t *testing.T) {
	table, lose := dynamotest.NewTable(t, dynamotest.Faults{}), false
	w := threadstest.NewOn(t, "a1", dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if lose && r.Operation == "TransactWriteItems" {
			return dynamotest.Cancelled("TransactionConflict")
		}
		return table.Answer(r)
	}))
	id := newLabel(t, w, "k1", "Travel")
	lose = true
	isReply(t, "deleted", labelCall(t, w, removeLabel, id, "", ""), http.StatusConflict, `{"error":{"kind":"conflict"}}`)
}

// Clients that are open hear that something changed, with no thread to name.
func TestLabelsTellTheListeners(t *testing.T) {
	w := threadstest.New(t, "a1")
	h, heard, address := newHandler(t), &committest.Heard{}, ""
	h.listeners = func(config aws.Config) commit.Listeners {
		address = *config.BaseEndpoint
		return heard
	}
	request := calls.CreateLabelRequest{Caller: asSubject().Caller, Acct: "a1", IdempotencyKey: "k1", Body: calls.NewLabel{Name: "Travel"}}
	for _, want := range [][]string{{"a1/"}, nil} { // the second is a repeat
		if reply, err := h.CreateLabel(t.Context(), request, newReader(t, w)); err != nil {
			t.Fatalf("the reply is %#v, with the error %v", reply, err)
		}
		heard.Expect(t, "a new label", want...)
	}
	if address == "" {
		t.Error("the listeners have no credentials")
	}
}
