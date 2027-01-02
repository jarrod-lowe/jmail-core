package timers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit/committest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modify"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	account  = "a1"
	thursday = "2027-01-07"
	friday   = "2027-01-08"
	saturday = "2027-01-09"
)

// seven is when a day starts, in summer.
func seven(t *testing.T, day string) time.Time {
	t.Helper()
	at, err := time.Parse(time.DateTime, day+" 07:00:00")
	if err != nil {
		t.Fatal(err)
	}
	return at.Add(-13 * time.Hour)
}

type world struct {
	*testing.T
	*threadstest.World
	client *dynamodb.Client
	heard  *committest.Heard
	stored int
}

func newWorld(t *testing.T, faults dynamotest.Faults) *world {
	t.Helper()
	table := dynamotest.NewTable(t, faults)
	return worldOn(t, table.Answer)
}

// worldOn is one whose DynamoDB gives these answers.
func worldOn(t *testing.T, answer dynamotest.Answer) *world {
	t.Helper()
	w := &world{T: t, heard: &committest.Heard{}}
	w.World = threadstest.NewOn(t, account, dynamotest.New(t, answer))
	w.client = dynamodb.NewFromConfig(w.Config)
	return w
}

// at gives the timers as they are at this time.
func (w *world) at(now time.Time) *Timers {
	w.Helper()
	timers := New(w.client, threadstest.Table, account, w.heard)
	timers.now = func() time.Time { return now }
	return timers
}

// comes brings back what is due on a day, just after that started. It has to be this many threads.
func (w *world) comes(day string, want int) {
	w.Helper()
	if n, err := w.at(seven(w.T, day)).Come(w.Context()); err != nil || n != want {
		w.Errorf("%d threads came on %s, and not %d, with the error %v", n, day, want, err)
	}
}

// arrives stores a message, and gives the ID of its thread. One that is in no conversation starts a thread.
func (w *world) arrives(conversation string) string {
	w.Helper()
	w.stored++
	n := w.stored
	stored := w.Store(contract.Content{Text: contract.Text{Body: "Hello", Full: "Hello"}}, func(e *contract.Envelope, _ *[]intake.File) {
		e.Threading = contract.Threading{Own: e.DedupeKey}
		if conversation != "" {
			e.Threading.Joins = []string{conversation}
		}
		e.SortAt, e.SenderVerified = threadstest.At.Add(time.Duration(n)*time.Minute), contract.VerifiedYes
		e.Participants = []contract.Participant{{Role: contract.RoleFrom, Address: contract.Address{Kind: "madeup", Value: "one@madeup.example"}}}
	})
	return stored.ThreadID
}

func (w *world) change(c modify.Change) {
	w.Helper()
	w.stored++
	results, err := modify.New(w.client, threadstest.Table, account, "u1", commit.Nobody).
		Do(w.Context(), fmt.Sprint("k", w.stored), []modify.Change{c})
	if err != nil || results[0].Thread == nil || results[0].Conflict || results[0].TooManyLabels {
		w.Fatalf("the change was refused, or has the error %v", err)
	}
}

// until is a timer that a person set for the start of a day, when the thread goes to now.
func until(t *testing.T, day string) *lists.Timer {
	t.Helper()
	timer, _ := lists.NewTimer(seven(t, day), lists.ByYou, map[string]any{"next": rules.ID("now")}, seven(t, day))
	return timer
}

// putOff makes a thread that waits for a day.
func (w *world) putOff(day string) string {
	w.Helper()
	id := w.arrives("")
	w.change(modify.Change{Thread: id, Place: "day", Timer: until(w.T, day), Arrived: 1})
	return id
}

func (w *world) thread(id string) lists.Thread {
	w.Helper()
	shown, err := lists.Show(account, w.row(rows.ThreadKey(account, id)))
	if err != nil {
		w.Fatal(err)
	}
	return shown
}

func (w *world) row(key rows.Item) rows.Item {
	w.Helper()
	reply, err := w.client.GetItem(w.Context(), &dynamodb.GetItemInput{
		TableName: aws.String(threadstest.Table), Key: key, ConsistentRead: aws.Bool(true),
	})
	if err != nil || reply.Item == nil {
		w.Fatalf("a row can't be read, or isn't there: %v", err)
	}
	return reply.Item
}

// keys gives the sort keys of a partition of the account.
func (w *world) keys(partition string) (keys []string) {
	w.Helper()
	for _, row := range w.partition(partition) {
		keys = append(keys, text(row[rows.SK]))
	}
	return keys
}

func (w *world) partition(name string) []rows.Item {
	w.Helper()
	reply, err := w.client.Query(w.Context(), &dynamodb.QueryInput{
		TableName: aws.String(threadstest.Table), ConsistentRead: aws.Bool(true),
		KeyConditionExpression: aws.String("PK = :pk"), ExpressionAttributeValues: rows.Item{":pk": rows.Text("A#" + account + "#" + name)},
	})
	if err != nil {
		w.Fatal(err)
	}
	return reply.Items
}

// isIn fails unless the thread is in a place, and in the list of that, with a timer for this day, or none for no day.
func (w *world) isIn(what, id, place, day string) {
	w.Helper()
	var timer *lists.Timer
	var row []string
	if day != "" {
		timer = until(w.T, day)
		row = []string{text(rows.DueKey(account, timer.At, id)[rows.SK])}
	}
	got := w.thread(id)
	if got.Place != place || !got.Timer.Is(timer) {
		w.Errorf("%s: the thread is in %s, with the timer %+v", what, got.Place, got.Timer)
	}
	isOf := func(key string) bool { return strings.HasSuffix(key, "#"+id) }
	if !slices.ContainsFunc(w.keys("L#"+place), isOf) {
		w.Errorf("%s: it isn't in the list", what)
	}
	if due := slices.DeleteFunc(w.keys("DUE"), func(key string) bool { return !isOf(key) }); !slices.Equal(due, row) {
		w.Errorf("%s: its timers are %q", what, due)
	}
}

func (w *world) changer() *ownrules.Changer {
	return ownrules.NewChanger(w.client, threadstest.Table, account, "u1", commit.Nobody)
}

// has adds a rule for when time comes, above "Its time".
func (w *world) has(id string, steps ...ownrules.Step) {
	w.Helper()
	if _, err := w.changer().Create(w.Context(), id,
		ownrules.Rule{ID: id, When: ownrules.TimeComes, Name: id, Steps: steps}, ownrules.Position{Before: "its-time"}); err != nil {
		w.Fatal(err)
	}
}

func (w *world) makes(count int) (ids []string) {
	w.Helper()
	changer := ownlabels.New(w.client, threadstest.Table, account, "u1", commit.Nobody)
	for n := range count {
		label, err := changer.Create(w.Context(), fmt.Sprint("label", n), fmt.Sprint("Made up ", n))
		if err != nil {
			w.Fatal(err)
		}
		ids = append(ids, label.ID)
	}
	return ids
}

func ref(name string) any { return map[string]any{"ref": name} }
func id(name string) any  { return map[string]any{"id": name} }

var (
	looks = ownrules.Step{Run: "thread", Args: map[string]any{"thread": ref("trigger.thread")}}
	stops = ownrules.Step{Stop: true}
)

func moves(place string) ownrules.Step {
	return ownrules.Step{Do: "moveThread", Args: map[string]any{"thread": ref("trigger.thread"), "place": id(place)}}
}

func putsOn(label string) ownrules.Step {
	return ownrules.Step{Do: "labelThread", Args: map[string]any{"thread": ref("trigger.thread"), "label": id(label)}}
}

func takesOff(label string) ownrules.Step {
	return ownrules.Step{Do: "unlabelThread", Args: map[string]any{"thread": ref("trigger.thread"), "label": id(label)}}
}

// A timer comes at its time, to the millisecond, and one in the past as soon as anything looks.
func TestWhenATimerComes(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	at := seven(t, friday).Add(123 * time.Millisecond)
	id := w.arrives("")
	late, _ := lists.NewTimer(at, lists.ByYou, nil, at)
	w.change(modify.Change{Thread: id, Timer: late})
	for _, c := range []struct {
		after time.Duration
		come  int
	}{{-time.Millisecond, 0}, {0, 1}, {0, 0}} {
		if n, err := w.at(at.Add(c.after)).Come(t.Context()); n != c.come || err != nil {
			t.Errorf("%v after its time, %d came, with the error %v", c.after, n, err)
		}
	}
	w.change(modify.Change{Thread: id, Timer: until(t, "1970-01-02")})
	w.comes(friday, 1)
	w.isIn("one from long ago", id, "now", "")
}

// Those that step 6.12 made only say a day. They are in the test environment, and never come.
func TestTimersFromBefore(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	id := w.putOff(friday)
	row := w.row(rows.ThreadKey(account, id))
	old := rows.Item{"date": rows.Text(friday), "next": rows.Text("now")}
	row["timer"] = &types.AttributeValueMemberM{Value: old}
	w.Put(row)
	w.Remove(rows.DueKey(account, seven(t, friday), id))
	due := rows.DueKey(account, seven(t, friday), id)
	due[rows.SK] = rows.Text("day#" + friday + "#" + id)
	w.Put(due)
	w.comes(saturday, 0)
	if got := w.thread(id); got.Timer != nil || got.Place != "day" {
		t.Errorf("it is in %s, with the timer %+v", got.Place, got.Timer)
	}
	w.change(modify.Change{Thread: id, Place: "archive", Arrived: 1})
}

// The done-when of step 6.25.
func TestAThreadComesBackOnItsDay(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	thread, other := w.putOff(friday), w.putOff(saturday)
	before, position := w.thread(thread), w.keys("L#all")
	w.comes(thursday, 0)
	if n, err := w.at(seven(t, friday).Add(-time.Second)).Come(t.Context()); n != 0 || err != nil {
		t.Errorf("before 7 am, %d came, with the error %v", n, err)
	}
	w.isIn("before its day", thread, "day", friday)
	w.heard.Expect(t, "before its day")

	w.comes(friday, 1)
	w.isIn("on its day", thread, "now", "")
	w.isIn("one for the next day", other, "day", saturday)
	w.heard.Expect(t, "on its day", account+"/"+thread)
	after := w.thread(thread)
	if i := slices.IndexFunc(after.Labels, func(l lists.Label) bool { return l.ID == "now" }); i < 0 ||
		after.Labels[i].By != "its-time" || after.Labels[i].From != "day" || !after.Labels[i].At.Equal(seven(t, friday)) {
		t.Errorf("its labels are %+v", after.Labels)
	}
	if after.Unread != before.Unread || !after.LastAt.Equal(before.LastAt) || !slices.Equal(w.keys("L#all"), position) {
		t.Error("it isn't where it was in the list, or as unread as it was")
	}
	log := w.partition("LOG")
	said := log[len(log)-1]
	if text(said["who"]) != "core#time.comes" || !reflect.DeepEqual(said["threads"], &types.AttributeValueMemberL{Value: []types.AttributeValue{rows.Text(thread)}}) {
		t.Errorf("the log says %v", said)
	}

	w.comes(friday, 0) // as a second message for the same hour would
	if again := w.thread(thread); again.Rev != after.Rev {
		t.Error("the second time changed it")
	}
	w.heard.Expect(t, "the second time")
}

// What a person did after the timers were read, and before the thread's turn, counts.
func TestWhatChangedMeanwhile(t *testing.T) {
	for name, c := range map[string]struct {
		change     modify.Change
		place, day string
	}{
		"archived":      {modify.Change{Place: "archive", Arrived: 1}, "archive", ""},
		"another day":   {modify.Change{Timer: until(t, saturday)}, "day", saturday},
		"an undo":       {modify.Change{Place: "desk", Timer: until(t, friday), Arrived: 1}, "now", ""},
		"cleared":       {modify.Change{ClearTimer: true}, "day", ""},
		"an older day":  {modify.Change{Timer: until(t, thursday)}, "now", ""},
		"only labelled": {modify.Change{PutOn: []string{"flagged"}}, "now", ""},
	} {
		w := newWorld(t, dynamotest.Faults{})
		c.change.Thread = w.putOff(friday)
		w.change(c.change)
		_, err := w.at(seven(t, friday)).one(t.Context(), c.change.Thread, seven(t, friday))
		if err != nil {
			t.Error(err)
		}
		w.isIn(name, c.change.Thread, c.place, c.day)
	}
	w := newWorld(t, dynamotest.Faults{})
	if came, err := w.at(seven(t, friday)).one(t.Context(), threadstest.ID(1), seven(t, friday)); came || err != nil {
		t.Errorf("a thread that is gone: %v, %v", came, err)
	}
}

// Nothing looked for days, and there are more than are read together. The oldest come first.
func TestDaysThatWereMissed(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	days := []string{saturday, "2026-12-31", friday, thursday, "2027-01-10"}
	var ids, want []string
	for _, day := range days {
		ids = append(ids, w.putOff(day))
	}
	for _, i := range []int{1, 3, 2, 0} {
		want = append(want, account+"/"+ids[i])
	}
	timers := w.at(seven(t, saturday))
	timers.atOnce = 2
	if n, err := timers.Come(t.Context()); n != 4 || err != nil {
		t.Errorf("%d came, with the error %v", n, err)
	}
	w.heard.Expect(t, "after days", want...)
	w.isIn("the one to come", ids[4], "day", "2027-01-10")
}

// A thread in any place can have a timer, and one in trash comes back too.
func TestATimerInAnyPlace(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	threads := map[string]string{}
	for _, place := range []string{"desk", "archive", "trash", "spam", "now"} {
		threads[place] = w.arrives("")
		w.change(modify.Change{Thread: threads[place], Place: place, Timer: until(t, friday), Arrived: 1})
	}
	threads["inbox"] = w.arrives("")
	w.change(modify.Change{Thread: threads["inbox"], Timer: until(t, friday)})
	w.comes(friday, 6)
	for place, thread := range threads {
		w.isIn("from "+place, thread, "now", "")
	}
}

// The rules run once. If none moves the thread, its day is gone all the same.
func TestWithoutTheRule(t *testing.T) {
	for name, without := range map[string]func(*world) error{
		"it is off": func(w *world) error {
			_, err := w.changer().Change(w.Context(), "its-time", ownrules.Change{Enabled: new(false)})
			return err
		},
		"it is deleted":      func(w *world) error { _, err := w.changer().Delete(w.Context(), "its-time"); return err },
		"one above it stops": func(w *world) error { w.has("mine", stops); return nil },
	} {
		w := newWorld(t, dynamotest.Faults{})
		if err := without(w); err != nil {
			t.Fatal(err)
		}
		thread := w.putOff(friday)
		w.comes(friday, 1)
		w.isIn(name, thread, "day", "")
		w.heard.Expect(t, name, account+"/"+thread)
		w.comes(saturday, 0)
	}
}

func TestRulesOfTheAccountsOwn(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	both := w.makes(2)
	label, last := both[0], both[1]
	asks := ownrules.Step{Run: "timer", Args: map[string]any{"thread": ref("trigger.thread")}}
	w.has("labels", looks, asks,
		ownrules.Step{If: []any{"thread.onlyFrom", "is", []any{"one@madeup.example"}}},
		ownrules.Step{If: []any{"timer.next", "is", []any{id("now")}}}, putsOn(label), takesOff("flagged"))
	w.has("moves", looks, ownrules.Step{If: []any{"thread.labels", "contains", []any{id(label)}}}, moves("desk"))
	// The timer that came can still be read, as it is what these rules run for. But the thread has moved already.
	w.has("again", asks, ownrules.Step{If: []any{"timer.next", "exists"}}, moves("trash"), putsOn(last))
	thread := w.putOff(friday)
	w.comes(friday, 1)
	w.isIn("moved by the first rule", thread, "desk", "")
	by := map[string]string{}
	for _, l := range w.thread(thread).Labels {
		by[l.ID] = l.By
	}
	if want := map[string]string{"desk": "moves", label: "labels", last: "again"}; !reflect.DeepEqual(by, want) {
		t.Errorf("its labels are by %v, and not %v", by, want)
	}
}

// What brings a thread back can mark it, and then the rules for a thread that moved run, in the same change.
func TestTheRulesForAMoveRunWhenTimeComes(t *testing.T) {
	marks := func(read bool) ownrules.Step {
		return ownrules.Step{Do: "setThread", Args: map[string]any{"thread": ref("trigger.thread"), "read": read}}
	}
	for name, c := range map[string]struct {
		moves  bool // whether a rule moves the thread
		unread bool // whether a rule for when time comes marks it so, or read
	}{"moved": {true, true}, "moved, and read": {true, false}, "not moved": {false, true}} {
		w := newWorld(t, dynamotest.Faults{})
		label := w.makes(1)[0]
		thread := w.putOff(friday)
		w.change(modify.Change{Thread: thread, Read: new(c.unread), Arrived: 1}) // the other way round
		w.has("marks", marks(!c.unread))
		if !c.moves {
			if _, err := w.changer().Delete(t.Context(), "its-time"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := w.changer().Create(t.Context(), "moved", ownrules.Rule{ID: "moved", When: ownrules.Moved, Name: "Moved", Steps: []ownrules.Step{
			looks, {If: []any{"trigger.movedBy", "is", []any{"rule:its-time"}}}, {If: []any{"thread.hasUnread", "is", []any{c.unread}}}, putsOn(label),
		}}, ownrules.Position{At: ownrules.First}); err != nil {
			t.Fatal(err)
		}
		w.comes(friday, 1)
		got := w.thread(thread)
		if got.Unread != c.unread || slices.ContainsFunc(got.Labels, func(l lists.Label) bool { return l.ID == label }) != c.moves {
			t.Errorf("%s: unread is %t, and its labels are %+v", name, got.Unread, got.Labels)
		}
	}
}

// A rule that can't do what it says ends there or does nothing, and the thread still comes back.
func TestRulesThatCanNotBeDone(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	labels := w.makes(10)
	w.has("one-too-many", putsOn(labels[9]))
	thread := w.putOff(friday)
	w.change(modify.Change{Thread: thread, PutOn: labels[:9]})
	w.comes(friday, 1)
	w.isIn("with nine labels", thread, "now", "")
	if got := w.thread(thread).Labels; len(got) != 10 || slices.ContainsFunc(got, func(l lists.Label) bool { return l.ID == labels[9] }) {
		t.Errorf("its labels are %+v", got)
	}

	// No rule like these can be saved. Those for messages need one.
	w = newWorld(t, dynamotest.Faults{})
	message := map[string]any{"message": id("made-up")}
	var all []ownrules.Rule
	for n, step := range []ownrules.Step{
		{Run: "message", Args: message}, {Run: "findThread", Args: message}, {Run: "github", Args: message}, {Run: "nothing"},
		{Do: "joinThread", Args: map[string]any{"message": id("made-up"), "thread": id("new")}},
		{Do: "setMessage", Args: map[string]any{"message": id("made-up"), "read": true}},
	} {
		all = append(all, ownrules.Rule{ID: fmt.Sprint("r", n), When: ownrules.TimeComes, Name: "R", Steps: []ownrules.Step{step, moves("trash")}})
	}
	all = append(all, ownrules.Rule{ID: "mine", When: ownrules.TimeComes, Name: "Mine", Steps: []ownrules.Step{moves("desk")}})
	items, err := ownrules.Items(account, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		item[rows.Rev] = rows.Text("made-up")
		w.Put(item)
	}
	thread = w.putOff(friday)
	w.comes(friday, 1)
	w.isIn("with unknown steps", thread, "desk", "")
}

// One that fails keeps its day, and the others still come.
func TestOneThatFails(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	broken := ""
	w := worldOn(t, func(r dynamotest.Request) (int, string) {
		if r.Operation == "GetItem" && broken != "" && strings.Contains(fmt.Sprint(r.Body["Key"]), broken) {
			return http.StatusBadRequest, `{"__type":"ValidationException"}`
		}
		return table.Answer(r)
	})
	first, second, third := w.putOff(thursday), w.putOff(friday), w.putOff(friday)
	broken = first
	n, err := w.at(seven(t, friday)).Come(t.Context())
	if n != 2 || err == nil || strings.Contains(err.Error(), first) || !strings.HasPrefix(err.Error(), "1 of the threads") {
		t.Errorf("%d came, with the error %v", n, err)
	}
	broken = ""
	w.isIn("the one that failed", first, "day", thursday)
	w.isIn("one after it", second, "now", "")
	w.isIn("another", third, "now", "")
	w.comes(friday, 1)
	w.isIn("tried again", first, "now", "")
	last := w.putOff(friday)
	broken = "#RULES"
	if n, err := w.at(seven(t, friday)).Come(t.Context()); n != 0 || err == nil {
		t.Errorf("without the rules, %d came, with the error %v", n, err)
	}
	broken = ""
	w.isIn("without the rules", last, "day", friday)
}

func TestNoTimeForAll(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	thread := w.putOff(friday)
	ctx, cancel := context.WithTimeout(t.Context(), enough-time.Second)
	defer cancel()
	if n, err := w.at(seven(t, friday)).Come(ctx); n != 0 || !errors.Is(err, ErrUnfinished) {
		t.Errorf("%d came, with the error %v", n, err)
	}
	w.isIn("not done yet", thread, "day", friday)
	w.comes(friday, 1)
}

// The reply to a change is lost, and it isn't made twice.
func TestLostReplies(t *testing.T) {
	table, loses, changes := dynamotest.NewTable(t, dynamotest.Faults{}), false, 0
	w := worldOn(t, func(r dynamotest.Request) (int, string) {
		status, body := table.Answer(r)
		if loses && r.Operation == "TransactWriteItems" {
			if changes++; changes%2 == 1 {
				return dynamotest.Lost, ""
			}
		}
		return status, body
	})
	first, second := w.putOff(friday), w.putOff(friday)
	w.client, loses = dynamodb.NewFromConfig(w.Config, func(o *dynamodb.Options) { o.RetryMaxAttempts = 3 }), true
	w.comes(friday, 2)
	if changes != 4 {
		t.Errorf("there were %d transactions, and not 2 that each came twice", changes)
	}
	w.isIn("the first", first, "now", "")
	w.isIn("the second", second, "now", "")
}

// Two messages for the same account at once, while mail comes and a person moves threads. Each thread comes back once at most,
// and the months of each list still add up.
func TestTimersThatComeWhileMuchHappens(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{Conflict: 0.05})
	var ids []string
	for range 12 {
		ids = append(ids, w.putOff(friday))
	}
	came := make([]int, 2)
	var group sync.WaitGroup
	for i := range came {
		group.Go(func() {
			n, err := w.at(seven(t, friday)).Come(t.Context())
			if err != nil {
				t.Error(err)
			}
			came[i] = n
		})
	}
	group.Go(func() {
		for n, id := range ids[:6] {
			c := modify.Change{Thread: id, Place: "archive", Arrived: 1}
			if n%2 == 0 {
				c = modify.Change{Thread: id, Timer: until(t, saturday)}
			}
			if _, err := modify.New(w.client, threadstest.Table, account, "u1", commit.Nobody).Do(t.Context(), fmt.Sprint("m", n), []modify.Change{c}); err != nil {
				t.Error(err)
			}
		}
	})
	group.Wait()
	if total := came[0] + came[1]; total < 6 || total > 12 {
		t.Errorf("%v came", came)
	}
	in := map[string]int64{}
	for n, id := range ids {
		got := w.thread(id)
		in[got.Place]++
		day := ""
		if got.Timer.Is(until(t, saturday)) {
			day = saturday
		}
		w.isIn("at the end", id, got.Place, day)
		if n >= 6 && (got.Place != "now" || day != "") {
			t.Errorf("thread %d is in %s, with the day %q", n, got.Place, day)
		}
	}
	in["all"] = int64(len(ids))
	for _, list := range []string{"day", "now", "archive", "all"} {
		totals, err := lists.Sum(t.Context(), w.client, threadstest.Table, account, list)
		if err != nil || totals.Total != in[list] || len(w.keys("L#"+list)) != int(in[list]) {
			t.Errorf("%s says %+v, and has %d of %d threads: %v", list, totals, len(w.keys("L#"+list)), in[list], err)
		}
	}
}

// The most rows that one thread can change: it is unread, has all the labels that it can, and swaps them, and the account gets
// its first copy of the rules with it. There are never as many as DynamoDB refuses.
func TestTheMostRowsOfOne(t *testing.T) {
	table, sizes := dynamotest.NewTable(t, dynamotest.Faults{}), []int(nil) // of the transactions
	w := worldOn(t, func(r dynamotest.Request) (int, string) {
		if items, ok := r.Body["TransactItems"].([]any); ok {
			sizes = append(sizes, len(items))
		}
		return table.Answer(r)
	})
	labels := w.makes(9)
	thread := w.putOff(friday)
	w.change(modify.Change{Thread: thread, PutOn: append(slices.Clone(labels[:4]), "flagged")})
	steps := []ownrules.Step{}
	for _, label := range labels[4:] {
		steps = append(steps, putsOn(label))
	}
	w.has("mine", steps...)
	// The rules can look at two more threads, which the change then relies on.
	for n := range 3 {
		other := w.arrives("")
		w.has(fmt.Sprint("looks", n), ownrules.Step{Run: "thread", Args: map[string]any{"thread": id(other)}})
	}
	sizes = nil
	w.comes(friday, 1)
	w.isIn("with many rows", thread, "now", "")
	// The log, the thread, the rules, the old time, 2 other threads and 5 labels to put on, and for each of 14 lists a row and a month.
	if !slices.Equal(sizes, []int{11 + 2*14}) {
		t.Errorf("the transactions have %v rows", sizes)
	}
}

// An account that has had no mail since it had rules gets its copy with this change.
func TestTheFirstCopyOfTheRules(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	thread := w.putOff(friday)
	for _, key := range w.keys("RULES") {
		w.Remove(rows.RuleKey(account, key))
	}
	w.comes(friday, 1)
	w.isIn("with a new copy", thread, "now", "")
	if n := len(w.keys("RULES")); n != len(rules.Starting)+1 {
		t.Errorf("the account has %d rows of rules", n)
	}
}
