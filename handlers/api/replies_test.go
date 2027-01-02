package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

func TestEveryCallsReply(t *testing.T) {
	caller := &member{t: t, accounts: []string{"a1"}, types: twoTypes(t)}
	w := threadstest.New(t, "a1")
	stored := w.Store(saying("Hello", "<p>Hello</p>"), nil)
	version := threadOf(t, w, stored.ThreadID, "").Messages[0].Content.Version
	labelled := threadstest.New(t, "a1")
	made := newLabel(t, labelled, "k1", "Travel")
	sam := newContact(t, labelled, "k4", "sam@home.example")
	noted := threadstest.New(t, "a1")
	note := savedMessage(t, noted, "k1", aNote("Made up", ""))
	_, found := searchFor(t, newFinder(t), "roof")
	apitest.EveryCall(t, "api", map[string]apitest.Reply{
		"startup":     send(t, caller, getStartup, claims()),
		"words":       send(t, caller, getWords, claims()),
		"listThreads": send(t, caller, getThreads, claims()),
		"getThread":   sendTo(t, newReader(t, w), getThread, map[string]string{"acct": "a1", "thread": stored.ThreadID}, "content=auto", claims()),
		"getContent": sendTo(t, newReader(t, w), getContent,
			map[string]string{"acct": "a1", "message": stored.MessageID, "version": version}, "", claims()),
		"linkFiles": link(t, newReader(t, w), "a1", [2]string{stored.MessageID, "raw"}, [2]string{stored.MessageID, "p1"}),
		"modifyThreads": change(t, newReader(t, w), "a1", "k1",
			fmt.Sprintf(`{"threads":[{"id":%q,"place":"day","arrived":1,"timer":{"at":"2027-01-08T18:00:00Z","values":{"next":{"id":"now"},"what":"a"}}},{"id":%q,"seen":false}]}`, stored.ThreadID, madeUpThread)),
		"modifyMessages":   markMessages(t, newReader(t, w), "a1", "k2", marksOf(stored.ThreadID, true, stored.MessageID)),
		"createMessage":    writes(t, newWriter(t, threadstest.New(t, "a1")), "a1", "k1", aNote("Made up", "")),
		"changeMessage":    changes(t, newWriter(t, noted), "a1", note.MessageId, "k2", aChange(note.Version, "Made up again")),
		"search":           found,
		"createLabel":      labelCall(t, labelled, postLabel, "", "k2", `{"name":"Shops"}`),
		"listLabels":       labelCall(t, labelled, getLabels, "", "", ""),
		"renameLabel":      labelCall(t, labelled, patchLabel, made, "", `{"name":"Trips"}`),
		"deleteLabel":      labelCall(t, labelled, removeLabel, made, "", ""),
		"restoreLabel":     labelCall(t, labelled, postRestore, "", "", `{"id":"`+made+`"}`),
		"listRules":        rulesOf(t, labelled, "a1"),
		"listDefaultRules": send(t, caller, getDefaults, claims()),
		"listRuleParts":    send(t, caller, getRuleParts, claims()),
		"createRule":       ruleCall(t, labelled, postRule, "", "k3", aRule("mine", `{"at":"last"}`)),
		"changeRule":       ruleCall(t, labelled, patchRule, "mine", "", `{"enabled":false}`),
		"deleteRule":       ruleCall(t, labelled, removeRule, "mine", "", ""),
		"createContact": contactCall(t, labelled, postContact, "", "k5",
			`{"name":"Shop","addresses":[`+emailOf("@shop.example")+`],"labels":["`+newLabel(t, labelled, "k6", "Orders")+`"]}`),
		"listContacts":  contactCall(t, labelled, getContacts, "", "", ""),
		"findContact":   contactCall(t, labelled, postFind, "", "", `{"address":`+emailOf("a@mail.shop.example")+`}`),
		"changeContact": contactCall(t, labelled, patchContact, sam, "", `{"name":"Sam"}`),
		"deleteContact": contactCall(t, labelled, removeContact, sam, "", ""),
		"checkLimits":   send(t, caller, getCheckLimits, claims()),
	})
}

// rdk asks the handler for the body of each error that no method answered.
func TestEveryCallsErrors(t *testing.T) {
	handler := newHandler(t)
	for _, operation := range []string{"startup", "words", "listThreads", "getThread", "getContent", "linkFiles", "modifyThreads", "modifyMessages", "createMessage", "changeMessage", "search",
		"listLabels", "createLabel", "renameLabel", "deleteLabel", "restoreLabel", "listRules", "listDefaultRules", "listRuleParts", "createRule", "changeRule", "deleteRule",
		"listContacts", "createContact", "changeContact", "deleteContact", "findContact", "checkLimits",
	} {
		for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusInternalServerError} {
			apitest.Check(t, operation, errorReply(t, handler, status))
		}
	}
}

func errorReply(t *testing.T, handler *Handler, status int) apitest.Reply {
	t.Helper()
	reply := handler.Problem(t.Context(), httpapi.Problem{Status: status})
	body, err := json.Marshal(reply.Body)
	if err != nil {
		t.Fatal(err)
	}
	return apitest.Reply{Status: status, ContentType: reply.ContentType, Body: string(body)}
}
