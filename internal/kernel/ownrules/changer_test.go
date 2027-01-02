package ownrules

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func (w *world) changer() *Changer { return NewChanger(w.client, "main", account, "u1", commit.Nobody) }

// ids gives those of the rules for a message that arrives that are listed, in order.
func (w *world) ids() (ids []string) { return w.idsFor(Arrives) }

func (w *world) idsFor(when string) (ids []string) {
	w.Helper()
	lists, err := Read(w.Context(), w.client, "main", account)
	if err != nil {
		w.Fatal(err)
	}
	for _, r := range lists[slices.IndexFunc(lists, func(l List) bool { return l.When == when })].Rules {
		ids = append(ids, r.ID)
	}
	return ids
}

// are checks which rules there are, in what order.
func (w *world) are(when, want string) {
	w.Helper()
	if got := strings.Join(w.ids(), " "); got != want {
		w.Errorf("%s: the rules are %q, and not %q", when, got, want)
	}
}

// good is a rule that can be saved.
func good(t *testing.T, id string) Rule {
	t.Helper()
	return Rule{ID: id, When: Arrives, Name: "Name of " + id, Steps: steps(t, asksMessage+`,`+ifIncoming)}
}

func (w *world) create(id string, to Position) {
	w.Helper()
	if _, err := w.changer().Create(w.Context(), "key-"+id, good(w.T, id), to); err != nil {
		w.Fatal(err)
	}
}

// changes changes a rule, which has to work.
func (w *world) changes(id string, with Change) Rule {
	w.Helper()
	r, err := w.changer().Change(w.Context(), id, with)
	if err != nil {
		w.Fatal(err)
	}
	return r
}

func (w *world) label(id string, isDeleted bool) {
	w.Helper()
	row := rows.LabelKey(account, id)
	row["name"] = rows.Text("made up")
	if isDeleted {
		row["deleted"] = rows.Number(1)
	}
	w.put(row)
}

// refused checks that an error is for a rule with exactly these mistakes.
func refused(t *testing.T, when string, err error, want ...Mistake) {
	t.Helper()
	got, ok := errors.AsType[*Refused](err)
	if !ok || !reflect.DeepEqual(got.Mistakes, want) {
		t.Errorf("%s: the error is %v, with %+v, and not for %v", when, err, got, want)
	}
}

func TestWhereARuleGoes(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.create("a", Position{Before: "join"}) // which makes the copy too
	w.are("before one", "suspect-mail github blocked-senders replies-to-you more-spam a join answers back-again")
	if ids, _ := w.runs(); len(ids) != 9 {
		t.Errorf("those that run are %q", ids)
	}
	w.create("b", Position{After: "back-again"})
	w.create("c", Position{At: First})
	w.create("d", Position{At: Last})
	w.are("after, first and last", "c suspect-mail github blocked-senders replies-to-you more-spam a join answers back-again b d")

	w.changes("c", Change{Position: &Position{After: "d"}})
	w.changes("d", Change{Position: &Position{At: First}})
	w.changes("b", Change{Position: &Position{Before: "a"}})
	w.changes("join", Change{Position: &Position{At: Last}})
	w.are("moved", "d suspect-mail github blocked-senders replies-to-you more-spam b a answers back-again c join")

	for name, c := range map[string]struct {
		to Position
		at string
	}{
		"a rule that isn't there": {Position{Before: "z"}, "/position/before"}, "itself": {Position{After: "a"}, "/position/after"},
		"one that runs after everything": {Position{After: "no-place"}, "/position/after"},
	} {
		_, err := w.changer().Change(t.Context(), "a", Change{Position: &c.to})
		refused(t, name, err, Mistake{c.at, notThere})
	}
	_, err := w.changer().Create(t.Context(), "k", Rule{ID: "you", When: Arrives, Name: "E", Steps: steps(t, `{}`)}, Position{Before: "z"})
	refused(t, "all at once", err, Mistake{"/id", reserved}, Mistake{"/steps/0", malformed}, Mistake{"/position/before", notThere})
	w.are("refused", "d suspect-mail github blocked-senders replies-to-you more-spam b a answers back-again c join")
}

func TestChangingARule(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	before := startingRule("join")
	name, about, off, on := "Mine", "Why", false, true

	w.changes("join", Change{Name: &before.Name, Enabled: &on, Steps: before.Steps, Position: &Position{Before: "answers"}})
	if n := len(w.stored()); n != 0 {
		t.Errorf("a change that changes nothing wrote %d rows", n)
	}

	r := w.changes("join", Change{Name: &name, Description: &about, Enabled: &off, Position: &Position{At: Last}})
	if r.Name != name || r.Description != about || r.IsOn() || r.From.Edited {
		t.Errorf("it is %+v", r)
	}
	w.are("changed", "suspect-mail github blocked-senders replies-to-you more-spam answers back-again join")
	if ids, _ := w.runs(); slices.Contains(ids, "join") || len(ids) != 7 {
		t.Errorf("those that run are %q", ids)
	}

	none := ""
	r = w.changes("join", Change{Description: &none, Enabled: &on, Steps: steps(t, asksMessage)})
	if r.Description != "" || !r.IsOn() || !r.From.Edited || len(r.Steps) != 1 {
		t.Errorf("it is %+v", r)
	}
	if r = w.changes("join", Change{Steps: before.Steps}); r.From.Edited {
		t.Error("it is still edited, with the steps that it had at first")
	}
	_, err := w.changer().Change(t.Context(), "join", Change{Name: &none, Steps: steps(t, `{"run":"a"}`)})
	refused(t, "a change", err, Mistake{"/name", empty}, Mistake{"/steps/0/run", unknownModule})
	long := strings.Repeat("a", MaxBytes)
	_, err = w.changer().Change(t.Context(), "join", Change{Description: &long})
	refused(t, "too long", err, Mistake{"", tooLong})
	for _, id := range []string{"nobody", "no-place"} {
		if _, err := w.changer().Change(t.Context(), id, Change{Name: &name}); !errors.Is(err, ErrNone) {
			t.Errorf("changing %s gives %v", id, err)
		}
	}
}

func TestDeletingRules(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	want := startingRule("join")
	if r, err := w.changer().Delete(t.Context(), "join"); err != nil || !reflect.DeepEqual(r, want) {
		t.Errorf("it gives %+v, with the error %v", r, err)
	}
	w.are("one gone", "suspect-mail github blocked-senders replies-to-you more-spam answers back-again")
	if _, err := w.changer().Delete(t.Context(), "join"); !errors.Is(err, ErrNone) {
		t.Errorf("the second time gives %v", err)
	}
	w.create("join", Position{At: First}) // its ID is free again
	for _, id := range w.ids() {
		if _, err := w.changer().Delete(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	w.are("all gone", "")
	if ids, _ := w.runs(); len(ids) != 0 {
		t.Errorf("those that run are %q", ids)
	}
	if stored := w.stored(); len(stored) != 5 { // the order, and those for what is saved, when time comes and a thread moves
		t.Fatalf("there are %d rows", len(stored))
	}
}

func TestARepeatedRequestForARule(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.label("lb_a", false)
	one := good(t, "a")
	one.Steps = steps(t, above+`{"if":["thread.labels","contains",[{"id":"lb_a"}]]}`)
	c, to := w.changer(), Position{Before: "join"}
	first, err := c.Create(t.Context(), "k", one, to)
	if err != nil {
		t.Fatal(err)
	}
	// What the request was checked against has gone since.
	w.label("lb_a", true)
	if _, err := c.Delete(t.Context(), "join"); err != nil {
		t.Fatal(err)
	}
	again, err := c.Create(t.Context(), "k", one, to)
	if err != nil || again.ID != first.ID || again.Problem != LabelDeleted {
		t.Errorf("a repeat gives %+v, with the error %v", again, err)
	}
	w.are("a repeat", "suspect-mail github blocked-senders replies-to-you more-spam a answers back-again")

	if _, err := c.Create(t.Context(), "k", one, Position{At: Last}); !errors.Is(err, repeats.ErrKeyUsed) {
		t.Errorf("the key with another position gives %v", err)
	}
	if _, err := c.Create(t.Context(), "k2", good(t, "a"), Position{At: Last}); !errors.Is(err, ErrTaken) {
		t.Errorf("the same ID with another key gives %v", err)
	}
	if _, err := c.Delete(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Create(t.Context(), "k", one, to); !errors.Is(err, ErrNone) {
		t.Errorf("a repeat after it was deleted gives %v", err)
	}
	c.now = func() time.Time { return time.Now().Add(repeats.Kept + time.Minute) }
	if _, err := c.Create(t.Context(), "k", good(t, "a"), Position{At: Last}); err != nil {
		t.Errorf("the key a day later gives %v", err)
	}
}

func TestTheMostRules(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	many := make([]Rule, most)
	for i := range many {
		many[i] = good(t, fmt.Sprintf("r%d", i))
	}
	w.has(many...)
	if _, err := w.changer().Create(t.Context(), "k", good(t, "a"), Position{At: Last}); !errors.Is(err, ErrTooMany) {
		t.Errorf("one more gives %v", err)
	}
	w.changes("r0", Change{Position: &Position{At: Last}})
	if _, err := w.changer().Delete(t.Context(), "r1"); err != nil {
		t.Fatal(err)
	}
	w.create("a", Position{At: Last})
}

func TestARuleWithADeletedLabel(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.has(good(t, "z"))
	w.label("lb_a", false)
	names := above + `{"if":["thread.labels","contains",[{"id":"flagged"},{"id":"lb_a"}]]}`
	r := good(t, "a")
	r.Steps = steps(t, names)
	if r, err := w.changer().Create(t.Context(), "k", r, Position{At: First}); err != nil || r.Problem != "" {
		t.Fatalf("it gives %+v, with the error %v", r, err)
	}
	runs := func(when string, want ...string) {
		t.Helper()
		if ids, _ := w.runs(); !slices.Equal(ids, want) {
			t.Errorf("%s: those that run are %q", when, ids)
		}
	}
	runs("it is there", "a", "z")
	w.label("lb_a", true)
	runs("it is deleted", "z")
	lists, err := Read(t.Context(), w.client, "main", account)
	if err != nil || lists[0].Rules[0].Problem != LabelDeleted || !lists[0].Rules[0].IsOn() || lists[0].Rules[1].Problem != "" {
		t.Errorf("the lists are %+v, with the error %v", lists, err)
	}

	// It can still be changed in any way.
	name, off, on := "Other", false, true
	if r := w.changes("a", Change{Name: &name, Enabled: &off, Position: &Position{At: Last}}); r.Problem != LabelDeleted {
		t.Errorf("it is %+v", r)
	}
	if r := w.changes("a", Change{Enabled: &on, Steps: steps(t, names+`,{"stop":true}`)}); r.Problem != LabelDeleted || !r.IsOn() {
		t.Errorf("turned on with other steps, it is %+v", r)
	}
	runs("it is turned on", "z")
	for _, row := range w.stored() {
		if strings.Contains(text(row[rule]), LabelDeleted) {
			t.Error("the problem is stored")
		}
	}
	w.label("lb_a", false)
	runs("it is restored", "z", "a")
	w.label("lb_a", true)
	if r, err := w.changer().Delete(t.Context(), "a"); err != nil || r.Problem != LabelDeleted {
		t.Errorf("deleting it gives %+v, with the error %v", r, err)
	}
}

// No label is read unless a rule that is on names one, as this is for each message that comes in.
func TestLabelsAreReadOnlyForARuleThatNamesOne(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := &world{t, dynamodb.NewFromConfig(table.Config())}
	reads := func() (n int) {
		for _, r := range table.Requests() {
			if r.Operation == "BatchGetItem" {
				n++
			}
		}
		return n
	}
	names := good(t, "a")
	names.Steps = steps(t, above+`{"if":["thread.labels","contains",[{"id":"lb_a"}]]}`)
	names.Enabled = new(false)
	w.has(names, good(t, "b"))
	if w.runs(); reads() != 0 {
		t.Errorf("there were %d reads for a rule that is off", reads())
	}
	names.Enabled = nil
	w.has(names, good(t, "b"))
	if ids, _ := w.runs(); reads() != 1 || !slices.Equal(ids, []string{"b"}) {
		t.Errorf("there were %d reads, and those that run are %q", reads(), ids)
	}
}

func TestTwoChangesAtOnce(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	var all sync.WaitGroup
	for i := range 4 { // the first of them makes the copy, and no more than one of them can
		all.Go(func() {
			id := fmt.Sprintf("r%d", i)
			if _, err := w.changer().Create(t.Context(), id, good(t, id), Position{At: First}); err != nil {
				t.Errorf("making %s: %v", id, err)
			}
		})
	}
	all.Go(func() {
		if _, err := w.changer().Delete(t.Context(), "join"); err != nil {
			t.Error(err)
		}
	})
	all.Wait()
	ids := w.ids()
	if len(ids) != 11 || slices.Contains(ids, "join") || len(w.stored()) != 16 {
		t.Errorf("the rules are %q", ids)
	}
}

// A change that can't keep the others doesn't go through.
func TestAChangeKeepsWhatItCannotRead(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.has(good(t, "a"), made("bad"), good(t, "b"))
	row := rows.RuleKey(account, "bad")
	row[rule] = rows.Text("secret")
	w.put(row)
	said(t, func() {
		w.create("c", Position{After: "bad"})
		if _, err := w.changer().Create(t.Context(), "k", good(t, "bad"), Position{At: Last}); !errors.Is(err, ErrTaken) {
			t.Errorf("its ID gives %v", err)
		}
		if _, err := w.changer().Delete(t.Context(), "bad"); !errors.Is(err, ErrNone) {
			t.Errorf("deleting it gives %v", err)
		}
	})
	var meta rows.Item
	for _, row := range w.stored() {
		if text(row[rows.SK]) == text(rows.RulesKey(account)[rows.SK]) {
			meta = row
		}
	}
	lists := meta[order].(*types.AttributeValueMemberM).Value[Arrives].(*types.AttributeValueMemberL).Value
	if len(lists) != 4 || text(lists[1]) != "bad" || text(lists[2]) != "c" {
		t.Errorf("the order is %v", lists)
	}

	for name, broken := range map[string]types.AttributeValue{
		"no order": nil, "a list that isn't one": &types.AttributeValueMemberM{Value: rows.Item{Arrives: rows.Text("a")}},
	} {
		key := rows.RulesKey(account)
		if broken != nil {
			key[order] = broken
		}
		w.put(key)
		if _, err := w.changer().Create(t.Context(), "k3", good(t, "d"), Position{At: Last}); err == nil {
			t.Errorf("%s: it can be changed", name)
		}
	}
}

// What a change says to others is which rule, and nothing that a person wrote.
func TestTheLogOfAChange(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.has()
	w.create("a", Position{At: First})
	key := rows.LogKey(account, "")
	page, err := w.client.Query(t.Context(), &dynamodb.QueryInput{
		TableName: new("main"), KeyConditionExpression: new("PK = :pk"), ExpressionAttributeValues: rows.Item{":pk": key[rows.PK]},
		ConsistentRead: new(true),
	})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("the log is %v, with the error %v", page, err)
	}
	row := page.Items[0]
	if !reflect.DeepEqual(row["rules"], listOf("a")) || text(row["who"]) != "user#u1" || strings.Contains(fmt.Sprint(row), "Name") || len(row) != 12 {
		t.Errorf("the log has %v", row)
	}
}

func TestAFailedChange(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() })
	c := NewChanger(dynamodb.NewFromConfig(server.Config()), "main", account, "u1", commit.Nobody)
	if _, err := c.Delete(t.Context(), "a"); err == nil || errors.Is(err, ErrNone) {
		t.Errorf("the error is %v", err)
	}
}

// An account from before there were rules for when time comes has no such list. It gets the default one there as any other.
func TestTheFirstRuleOfAListThatTheAccountHasNot(t *testing.T) {
	itsTime := startingRule("its-time")
	for name, to := range map[string]Position{"first": {At: First}, "last": {At: Last}} {
		w := newWorld(t, dynamotest.Faults{})
		w.has(startingFor(Arrives)...)
		before := w.ids()
		if got := w.idsFor(TimeComes); len(got) != 0 {
			t.Fatalf("%s: the account has %q already", name, got)
		}
		_, err := w.changer().Create(t.Context(), "k0", itsTime, Position{After: "join"})
		refused(t, name+", beside one of another list", err, Mistake{"/position/after", notThere})
		r, err := w.changer().Create(t.Context(), "k1", itsTime, to)
		if err != nil || r.From.Edited {
			t.Fatalf("%s: it is %+v, with the error %v", name, r, err)
		}
		if got := w.idsFor(TimeComes); !slices.Equal(got, []string{"its-time"}) || !slices.Equal(w.ids(), before) {
			t.Errorf("%s: the rules are %q and %q", name, got, w.ids())
		}
		if _, err := w.changer().Delete(t.Context(), "its-time"); err != nil || len(w.idsFor(TimeComes)) != 0 {
			t.Errorf("%s: it can't be deleted again: %v", name, err)
		}
	}
}
