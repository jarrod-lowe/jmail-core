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
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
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
func ruleIDs(t *testing.T) []string {
	t.Helper()
	return ruleIDsFor(t, "message.arrives")
}

// ruleIDsFor gives those of the made-up account for an event, in order.
func ruleIDsFor(t *testing.T, event string) (ids []string) {
	t.Helper()
	reply := loggedIn(t).ListRules(smoke.CoreListRulesRequest{Acct: madeup.Account})
	reply.Answered()
	fits(t, "listRules", reply)
	is(t, "list the rules", reply, http.StatusOK)
	var got struct {
		Lists []struct {
			When  string
			Rules []struct{ ID string }
		}
	}
	reply.JSON(&got)
	for _, list := range got.Lists {
		if list.When != event {
			continue
		}
		for _, r := range list.Rules {
			ids = append(ids, r.ID)
		}
		return ids
	}
	t.Fatalf("there is no list for %s", event)
	return nil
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

// A rule puts mail in a thread that somebody picked, and looks whether it is there before it files it.
func TestCoreRulesThatJoinAPickedThread(t *testing.T) {
	beMember(t)
	beType(t)
	withoutOurs(t)
	defer withoutOurs(t)
	picked := titled(t, "Made up").ThreadID
	title := "Made up " + rand.Text()
	add := func(thread string) {
		t.Helper()
		request := adding(madeup.Account, rand.Text(), title, "archive")
		request.Body = map[string]any{
			"id": ourRule, "when": "message.arrives", "name": "Made up", "position": map[string]any{"at": "first"},
			"steps": []any{
				map[string]any{"run": "message", "args": map[string]any{"message": ref("trigger.message")}},
				map[string]any{"if": []any{"message.subject", "is", []any{title}}},
				map[string]any{"do": "joinThread", "args": map[string]any{"message": ref("trigger.message"), "thread": map[string]any{"id": thread}}},
				map[string]any{"run": "thread", "args": map[string]any{"thread": ref("joinThread.thread")}},
				map[string]any{"if": []any{"thread.id", "is", []any{map[string]any{"id": thread}}}},
				map[string]any{"do": "moveThread", "args": map[string]any{"thread": ref("thread.id"), "place": map[string]any{"id": "archive"}}},
			},
		}
		is(t, "add a rule", createRule(t, request), http.StatusOK)
	}
	add(picked)
	for range 2 {
		if got := titled(t, title).ThreadID; got != picked {
			t.Errorf("it is in the thread %s, and not in %s", got, picked)
		}
	}
	isPlaced(t, picked, "archive", ourRule, "inbox")

	withoutOurs(t)
	add("aaaaaaaaaaaaaaaaaaaaaaaaaa") // there is none, so the message starts one
	isPlaced(t, titled(t, title).ThreadID, "inbox", "core", "")
}

// The done-when of step 5.8: a rule with the module github says that a build failed, and which. The account's copy of the
// starting rules can be from before there was one for that, so this adds the steps that matter.
func TestCoreRulesSayWhatAMessageIsAbout(t *testing.T) {
	beMember(t)
	beType(t)
	withoutOurs(t)
	defer withoutOurs(t)
	name := "CI - made-up-" + rand.Text()
	title := "[made-up/site] Run failed: " + name + " (abc1234)"
	request := adding(madeup.Account, rand.Text(), title, "inbox")
	request.Body.(map[string]any)["steps"] = append(stepsFor(title, "inbox")[:2],
		map[string]any{"do": "setMessage", "args": map[string]any{"message": ref("trigger.message"), "senderKind": "notification"}},
		map[string]any{"run": "github", "args": map[string]any{"message": ref("trigger.message")}},
		map[string]any{"do": "setMessage", "args": map[string]any{"message": ref("trigger.message"), "about": ref("github.about")}},
	)
	is(t, "add a rule", createRule(t, request), http.StatusOK)

	reply := getThread(t, madeup.Account, titled(t, title).ThreadID)
	is(t, "get the thread", reply, http.StatusOK)
	type about struct{ Name, State, Says string }
	type sender struct {
		SenderKind string
		About      about
	}
	var got struct {
		Thread   sender
		Messages []sender
	}
	reply.JSON(&got)
	want := sender{"notification", about{name, "bad", "Failed"}}
	if got.Thread != want || len(got.Messages) != 1 || got.Messages[0] != want {
		t.Errorf("the reply says %+v", got)
	}
}

// The done-when of step 6.13: a rule goes by what a message's type found out. Mail whose check wasn't sure goes to spam, and other
// mail doesn't. The type has variables only meanwhile, so that it isn't in everybody's editor of rules in this environment.
func TestCoreRulesGoByATypesOwnVariables(t *testing.T) {
	beMember(t)
	register(t, madeUpType, madeuptype.WithVariables(madeUpType))
	defer beType(t)
	withoutOurs(t)
	defer withoutOurs(t)
	request := adding(madeup.Account, rand.Text(), "", "")
	body := request.Body.(map[string]any)
	body["position"], body["steps"] = map[string]any{"at": "first"}, []any{
		map[string]any{"run": madeUpType, "args": map[string]any{"message": ref("trigger.message")}},
		map[string]any{"if": []any{madeUpType + ".scan", "is", []any{"unsure", "unchecked"}}},
		map[string]any{"do": "joinThread", "args": map[string]any{"message": ref("trigger.message"), "thread": map[string]any{"id": "new"}}},
		map[string]any{"do": "moveThread", "args": map[string]any{"thread": ref("joinThread.thread"), "place": map[string]any{"id": "spam"}}},
		map[string]any{"stop": true},
	}
	is(t, "add a rule", createRule(t, request), http.StatusOK)
	for scan, where := range map[string]struct{ place, by string }{"unsure": {"spam", ourRule}, "clean": {"inbox", "core"}} {
		variables := map[string]any{"suspect": false, "scan": scan, "list": "club.example", "size": 1.5, "isUrgent": true}
		isPlaced(t, arrives(t, rand.Text(), "", time.Now(), variables).ThreadID, where.place, where.by, "")
	}
}

// A rule for when a time comes can be saved, with only what there is then. No time comes for the made-up account here, as the
// hourly run goes by the list of accounts, and that one isn't in it.
func TestCoreRulesForWhenATimeComes(t *testing.T) {
	beMember(t)
	withoutOurs(t)
	defer withoutOurs(t)
	add := func(steps ...any) *deploytest.Reply {
		t.Helper()
		request := adding(madeup.Account, rand.Text(), "", "")
		body := request.Body.(map[string]any)
		body["when"], body["steps"] = "time.comes", steps
		return createRule(t, request)
	}
	timer := map[string]any{"run": "timer", "args": map[string]any{"thread": ref("trigger.thread")}}
	moved := map[string]any{"do": "moveThread", "args": map[string]any{"thread": ref("trigger.thread"), "place": ref("timer.next")}}
	is(t, "add a rule", add(timer, map[string]any{"if": []any{"timer.what", "is", []any{"made up"}}}, moved), http.StatusOK)
	withoutOurs(t)
	for what, step := range map[string]map[string]any{
		"a module":  {"run": "findThread", "args": map[string]any{"message": ref("trigger.message")}},
		"an action": {"do": "setMessage", "args": map[string]any{"message": ref("trigger.message"), "seen": true}},
	} {
		is(t, what+" that needs a message", add(step), http.StatusBadRequest)
	}
}

// The done-when of step 6.20, but for the timer's coming, which the test above says why isn't tried here: a rule sets a timer for
// the account's own hour, a week ahead, with values of its own.
func TestCoreRulesThatSetATimer(t *testing.T) {
	beMember(t)
	beType(t)
	withoutOurs(t)
	defer withoutOurs(t)
	title := "Made up " + rand.Text()
	request := adding(madeup.Account, rand.Text(), title, "archive")
	request.Body.(map[string]any)["steps"] = append(stepsFor(title, "archive"),
		map[string]any{"run": "account"},
		map[string]any{"run": "times", "args": map[string]any{
			"from": ref("trigger.now"), "plusDays": 7, "atHour": ref("account.dayStartsAt"), "timeZone": ref("account.timeZone"),
		}},
		map[string]any{"do": "setTimer", "args": map[string]any{
			"thread": ref("message.thread"), "at": ref("times.time"), "next": map[string]any{"id": "trash"}, "what": "made up", "extraWeek": false,
		}},
	)
	is(t, "add a rule", createRule(t, request), http.StatusOK)
	thread := titled(t, title).ThreadID
	reply := getThread(t, madeup.Account, thread)
	is(t, "get the thread", reply, http.StatusOK)
	var got struct {
		Thread struct {
			Place string
			Timer *timer
		}
	}
	reply.JSON(&got)
	set := got.Thread.Timer
	if got.Thread.Place != "archive" || set == nil {
		t.Fatal("the thread isn't in the archive, or has no timer")
	}
	values := map[string]any{"next": map[string]any{"id": "trash"}, "what": "made up", "extraWeek": false}
	if set.By != ourRule || !reflect.DeepEqual(set.Values, values) {
		t.Errorf("the timer is by %s, with %v", set.By, set.Values)
	}
	account := startup(t).Accounts[0]
	zone, err := time.LoadLocation(account.TimeZone)
	if err != nil {
		t.Fatal(err)
	}
	// It is a week ahead by the calendar. The clock can change meanwhile, and midnight can pass.
	at, ahead := set.At.In(zone), time.Until(set.At)
	if at.Hour() != account.DayStartsAt || at.Minute() != 0 || ahead < 5*24*time.Hour || ahead > 9*24*time.Hour {
		t.Errorf("the timer is for %s", at)
	}
	cleared := map[string]any{"id": thread, "clearTimer": true}
	is(t, "clear the timer", modifyThreads(t, madeup.Account, rand.Text(), cleared), http.StatusOK)
}

// The done-when of step 6.26: archiving a thread marks it seen, and moving it elsewhere doesn't. The account's copy of the
// starting rules can be from before there was one for that, so this adds the same.
func TestCoreRulesForWhenAThreadMoves(t *testing.T) {
	beMember(t)
	beType(t)
	withoutOurs(t)
	defer withoutOurs(t)
	request := adding(madeup.Account, rand.Text(), "", "")
	body, moved := request.Body.(map[string]any), ref("trigger.thread")
	body["when"], body["steps"] = "thread.moved", []any{
		map[string]any{"run": "thread", "args": map[string]any{"thread": moved}},
		map[string]any{"if": []any{"thread.place", "is", []any{map[string]any{"id": "archive"}}}},
		map[string]any{"if": []any{"trigger.movedBy", "is", []any{"you"}}},
		map[string]any{"do": "setThread", "args": map[string]any{"thread": moved, "seen": true}},
	}
	is(t, "add a rule", createRule(t, request), http.StatusOK)
	thread := titled(t, "Made up").ThreadID
	known := arrivedOf(t, thread)
	for _, place := range []string{"desk", "archive"} {
		move := map[string]any{"id": thread, "place": place, "arrived": known}
		isNow(t, modifyThreads(t, madeup.Account, rand.Text(), move), place != "archive")
	}
	if inList(t, "unseen", thread) || !inList(t, "archive", thread) {
		t.Error("the thread is in the list of unseen ones, or not in the archive's")
	}
	move := map[string]any{"id": thread, "place": "inbox", "seen": false, "arrived": known}
	isNow(t, modifyThreads(t, madeup.Account, rand.Text(), move), true)
	move = map[string]any{"id": thread, "place": "archive", "seen": false, "arrived": known} // what somebody marks beats the rule
	isNow(t, modifyThreads(t, madeup.Account, rand.Text(), move), true)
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
