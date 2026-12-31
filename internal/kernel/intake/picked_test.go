package intake

import (
	"strconv"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// goneThread is written as the ID of a thread is, and there is none with it.
const goneThread = "aaaaaaaaaaaaaaaaaaaaaaaaaa"

func joins(thread any) ownrules.Step {
	return ownrules.Step{Do: "joinThread", Args: map[string]any{"message": ref("trigger.message"), "thread": thread}}
}

func looksAt(thread any) ownrules.Step {
	return ownrules.Step{Run: "thread", Args: map[string]any{"thread": thread}}
}

// aboveJoin adds a rule for all mail, or for mail that is surely from this person, where one that joins belongs.
func (w *world) aboveJoin(name, from string, then ...ownrules.Step) {
	w.Helper()
	steps := []ownrules.Step{{Run: "message", Args: map[string]any{"message": ref("trigger.message")}}}
	if from != "" {
		steps = append(steps, ownrules.Step{If: []any{"message.from", "is", []any{from + "@madeup.example"}}})
	}
	_, err := w.ruleChanger().Create(w.Context(), name,
		ownrules.Rule{ID: name, When: ownrules.Arrives, Name: name, Steps: append(steps, then...)}, ownrules.Position{Before: "join"})
	w.must(err)
}

// apart is a message whose keys lead nowhere.
func apart(t *testing.T, n int, from string) *message {
	t.Helper()
	m := said(t, n, from)
	m.envelope.Threading.Joins = nil
	return m
}

// "Joining a thread you picked" in the checks of architecture/README.md.
func TestJoiningAPickedThread(t *testing.T) {
	was := madeUpType
	madeUpType.Audience = contract.AudienceParticipants // so that a message of the account's own is to somebody
	defer func() { madeUpType = was }()
	w := newWorld(t)
	_, reports := w.stores(apart(t, 0, "ben"))
	mine := apart(t, 1, "me")
	mine.envelope.Direction = contract.DirectionOut
	_, conversation := w.stores(mine)
	picked := id(reports.ThreadID)
	w.aboveJoin("reports", "ana", joins(picked), looksAt(ref("joinThread.thread")),
		ownrules.Step{If: []any{"thread.id", "is", []any{picked}}},
		ownrules.Step{Do: "moveThread", Args: map[string]any{"thread": ref("thread.id"), "place": id("archive")}})

	row, got := w.stores(apart(t, 2, "ana"))
	decided(t, row, "reports", "reports")
	if got.ThreadID != reports.ThreadID {
		t.Error("a report isn't in the thread")
	}
	w.isIn(reports.ThreadID, "archive", "reports", "inbox")

	answer := apart(t, 3, "ben")
	answer.envelope.Threading.Joins = []string{"k2"}
	if _, got = w.stores(answer); got.ThreadID != reports.ThreadID {
		t.Error("an answer to a report isn't with it")
	}

	// Her answer stays with what it answers, and the rule sees that it isn't in the thread that it picked.
	answer = apart(t, 4, "ana")
	answer.envelope.Threading.Joins = []string{"k1"}
	row, got = w.stores(answer)
	decided(t, row, "replies-to-you", "")
	if got.ThreadID != conversation.ThreadID || lists.Place(w.rowOf(got.ThreadID)) == "archive" {
		t.Error("an answer to the account isn't with what it answers, or was archived")
	}

	forged := apart(t, 5, "ana")
	forged.envelope.SenderVerified = contract.VerifiedNo
	if _, got = w.stores(forged); got.ThreadID == reports.ThreadID {
		t.Error("a forged report is in the thread")
	}
	suspect := apart(t, 6, "ana")
	suspect.envelope.Variables[contract.VariableSuspect] = true
	if _, got = w.stores(suspect); got.ThreadID == reports.ThreadID {
		t.Error("suspect mail is in the thread")
	}

	w.movedTo(reports.ThreadID, "spam")
	_, err := w.ruleChanger().Change(t.Context(), "reports", ownrules.Change{Steps: []ownrules.Step{joins(picked)}})
	w.must(err)
	if _, got = w.stores(apart(t, 7, "ana")); got.ThreadID != reports.ThreadID {
		t.Error("a report isn't in the thread that was put in spam")
	}
	w.isInAsBefore(reports.ThreadID, "spam", "inbox")
}

// A thread that isn't there is no choice, so the rules below decide.
func TestJoiningAThreadThatIsGone(t *testing.T) {
	w := newWorld(t)
	w.aboveJoin("gone", "", joins(id(goneThread)), looksAt(ref("joinThread.thread")),
		ownrules.Step{If: []any{"thread.id", "exists"}},
		ownrules.Step{Do: "moveThread", Args: map[string]any{"thread": ref("thread.id"), "place": id("archive")}})
	row, first := w.stores(said(t, 0, "ana"))
	decided(t, row, "join", "core")
	row, got := w.stores(said(t, 1, "ana"))
	decided(t, row, "join", "")
	if got.ThreadID != first.ThreadID {
		t.Error("an answer isn't in the thread of what it answers")
	}
	_, err := w.ruleChanger().Delete(t.Context(), "join")
	w.must(err)
	row, _ = w.stores(said(t, 2, "ana"))
	decided(t, row, "core", "core")

	// A thread that is being deleted is as gone.
	w.aboveJoinPurging(first.ThreadID)
	if _, got = w.stores(apart(t, 3, "ana")); got.ThreadID == first.ThreadID {
		t.Error("a message is in a thread that is being deleted")
	}
}

// aboveJoinPurging has one rule, which joins a thread that is being deleted.
func (w *world) aboveJoinPurging(thread string) {
	w.Helper()
	row := w.rowOf(thread)
	row["purging"] = boolean(true)
	w.put(row)
	w.hasStored(ownrules.Rule{ID: "r", When: ownrules.Arrives, Name: "R", Steps: []ownrules.Step{joins(id(thread))}})
}

func TestAThreadForEachMessage(t *testing.T) {
	w := newWorld(t)
	w.aboveJoin("each", "ana", joins(id("new")))
	threads := map[string]bool{}
	for n := range 3 {
		row, got := w.stores(said(t, n, "ana"))
		decided(t, row, "each", "core")
		threads[got.ThreadID] = true
	}
	if len(threads) != 3 {
		t.Errorf("three messages are in %d threads", len(threads))
	}
	row, got := w.stores(said(t, 3, "ben"))
	decided(t, row, "join", "")
	if !threads[got.ThreadID] {
		t.Error("somebody else's answer isn't with what it answers")
	}
}

// Whatever threads the rules name, there is room in the transaction for the message.
func TestRulesThatNameManyThreads(t *testing.T) {
	// name gives an ID for each number.
	name := func(n int) string {
		return strings.Repeat("a", 23) + strings.Map(func(r rune) rune { return 'b' + r - '0' }, strconv.Itoa(1000 + n)[1:])
	}
	w := newWorld(t)
	_, first := w.stores(said(t, 0, "ana"))
	real := w.rowOf(first.ThreadID)
	var joining, looking []rules.Rule
	for n := range 150 {
		if n%2 == 0 { // half of them are there
			row := rows.ThreadKey("a1", name(n))
			for field, value := range real {
				if row[field] == nil {
					row[field] = value
				}
			}
			w.put(row)
		}
		thread := id(name(n))
		look := []rules.Step{rules.Step(looksAt(thread)), {If: []any{"thread.id", "is", []any{thread}}},
			{Do: "setMessage", Args: map[string]any{"message": ref("trigger.message"), "read": true}}}
		looking = append(looking, rules.Rule{ID: "look" + strconv.Itoa(n), Steps: look})
		joining = append(joining, rules.Rule{ID: "join" + strconv.Itoa(n), Steps: []rules.Step{rules.Step(joins(id(name(2*n + 1))))}})
	}
	got := gives(t, "thread")
	w.has(append(append(looking, joining...), starting()...)...)
	after(t, rules.After[:1]...) // the others look at the message's own thread
	row, second := w.stores(said(t, 1, "ana"))
	decided(t, row, "join", "")
	if second.ThreadID != first.ThreadID {
		t.Error("the message isn't in its thread")
	}
	given := 0
	for _, values := range (*got)[:150] {
		if values["id"] != nil {
			given++
		}
	}
	if given != 1 { // the second is one that isn't there
		t.Errorf("the rules were told of %d threads", given)
	}

	suspect := said(t, 2, "ana")
	suspect.envelope.Variables[contract.VariableSuspect] = true
	for i := range joining {
		joining[i].Steps = []rules.Step{rules.Step(joins(id(name(i))))}
	}
	w.has(joining...)
	row, _ = w.stores(suspect)
	decided(t, row, "core", "core")

	// A move runs the rules for many messages in one transaction.
	w.has(looking...)
	*got = nil
	messages := []rows.Item{needed(row), needed(row), needed(row)}
	if place := lists.Place(w.again(first.ThreadID, "archive", messages...)); place != "archive" {
		t.Errorf("after a move it is in %s", place)
	}
	told := map[any]bool{}
	for _, values := range *got {
		if values["id"] != nil {
			told[values["id"]] = true
		}
	}
	if len(told) != 1 {
		t.Errorf("at a move the rules were told of %d threads", len(told))
	}
}

// The thread that the message's keys lead to doesn't count, and nor does the one that it is in.
func TestWhichThreadsARuleCanLookAt(t *testing.T) {
	w := newWorld(t)
	var there []string
	for n := range 3 {
		_, got := w.stores(apart(t, n, "ana"))
		there = append(there, got.ThreadID)
	}
	_, found := w.stores(apart(t, 3, "ana"))
	got := gives(t, "thread")
	after(t, rules.After[:1]...)
	steps := []rules.Step{rules.Step(looksAt(id(there[0]))), rules.Step(looksAt(id(there[1]))), rules.Step(looksAt(id(there[2]))),
		rules.Step(looksAt(id(there[0]))), {Run: "findThread", Args: map[string]any{"message": ref("trigger.message")}},
		rules.Step(looksAt(ref("findThread.thread"))), rules.Step(joins(id(there[2]))), rules.Step(looksAt(ref("joinThread.thread")))}
	w.has(rules.Rule{ID: "r", Steps: steps})
	m := apart(t, 4, "ben")
	m.envelope.Threading.Joins = []string{"k3"}
	w.stores(m)
	for i, want := range []string{there[0], there[1], "", there[0], found.ThreadID, there[2]} {
		if is, _ := (*got)[i]["id"].(rules.ID); string(is) != want {
			t.Errorf("the %d. look gives %q, and not %q", i, is, want)
		}
	}
}

// One that a rule looked at first counts no more once the message is in it, or once its keys led there.
func TestLookingAtAThreadBeforeItIsTheMessages(t *testing.T) {
	w := newWorld(t)
	var there []string
	for n := range 5 {
		_, got := w.stores(apart(t, n, "ana"))
		there = append(there, got.ThreadID)
	}
	got := gives(t, "thread")
	after(t, rules.After[:1]...)
	look := func(n int) rules.Step { return rules.Step(looksAt(id(there[n]))) }
	w.has(rules.Rule{ID: "r", Steps: []rules.Step{
		look(0), look(4), rules.Step(joins(id(there[0]))),
		{Run: "findThread", Args: map[string]any{"message": ref("trigger.message")}}, look(1), look(2), look(3),
	}})
	m := apart(t, 5, "ben")
	m.envelope.Threading.Joins = []string{"k4"}
	w.stores(m)
	for i, want := range []string{there[0], there[4], there[1], there[2], ""} {
		if is, _ := (*got)[i]["id"].(rules.ID); string(is) != want {
			t.Errorf("the %d. look gives %q, and not %q", i, is, want)
		}
	}
}
