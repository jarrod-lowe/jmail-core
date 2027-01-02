package ownrules

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const account = "a1"

type world struct {
	*testing.T
	client *dynamodb.Client
}

func newWorld(t *testing.T, faults dynamotest.Faults) *world {
	t.Helper()
	return &world{t, dynamodb.NewFromConfig(dynamotest.NewTable(t, faults).Config())}
}

// runs gives the IDs of the rules that run, in a change that is saved, and that calls each of these after it has read them.
func (w *world) runs(then ...func()) (ids []string, tries int) {
	w.Helper()
	err := commit.New(w.client, "main", account, commit.Nobody).Do(w.Context(), func(ctx context.Context, tx *commit.Tx) error {
		tries++
		found, err := Running(ctx, tx, w.client, "main", account)
		if err != nil {
			return err
		}
		ids = nil
		for _, r := range found[Arrives] {
			ids = append(ids, r.ID)
		}
		for _, f := range then {
			f()
		}
		tx.PutUnread(rows.Item{rows.PK: rows.Text("made up"), rows.SK: rows.Text("META")})
		tx.Log(rows.Item{})
		return nil
	})
	if err != nil {
		w.Fatal(err)
	}
	return ids, tries
}

func (w *world) put(items ...rows.Item) {
	w.Helper()
	for _, item := range items {
		item[rows.Rev] = rows.Text("made-up")
		if _, err := w.client.PutItem(w.Context(), &dynamodb.PutItemInput{TableName: new("main"), Item: item}); err != nil {
			w.Fatal(err)
		}
	}
}

func (w *world) has(all ...Rule) {
	w.Helper()
	items, err := Items(account, all)
	if err != nil {
		w.Fatal(err)
	}
	w.put(items...)
}

func (w *world) stored() []rows.Item {
	w.Helper()
	found, err := read(w.Context(), w.client, "main", account)
	if err != nil {
		w.Fatal(err)
	}
	return found
}

func (w *world) lists() string {
	w.Helper()
	lists, err := Read(w.Context(), w.client, "main", account)
	if err != nil {
		w.Fatal(err)
	}
	data, err := json.Marshal(lists, json.Deterministic(true))
	if err != nil {
		w.Fatal(err)
	}
	return string(data)
}

func startingIDs() (ids []string) {
	for _, r := range startingFor(Arrives) {
		ids = append(ids, r.ID)
	}
	return ids
}

func made(id string) Rule {
	return Rule{ID: id, When: Arrives, Name: id, Steps: []Step{{Do: "a", Args: map[string]any{"n": 1.5}}, {Stop: true}}}
}

// said gives what was logged while f ran.
func said(t *testing.T, f func()) string {
	t.Helper()
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(was)
	f()
	return log.String()
}

func TestAnAccountGetsItsCopyOnce(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	before := w.lists()
	if len(w.stored()) != 0 {
		t.Fatal("reading the lists wrote a copy")
	}
	ids, _ := w.runs()
	if !slices.Equal(ids, startingIDs()) {
		t.Errorf("the rules are %q", ids)
	}
	if after := w.lists(); after != before {
		t.Errorf("the copy is not what the lists said it would be:\n%s\n%s", before, after)
	}
	if n := len(w.stored()); n != len(rules.Starting)+1 {
		t.Errorf("there are %d rows", n)
	}

	// The copy is the account's own, so another release doesn't change it.
	was := rules.Starting
	defer func() { rules.Starting = was }()
	rules.Starting = nil
	if ids, _ := w.runs(); !slices.Equal(ids, []string{"suspect-mail", "github", "blocked-senders", "replies-to-you", "more-spam", "join", "answers", "back-again"}) {
		t.Errorf("after another release, the rules are %q", ids)
	}
}

// What is stored has to stay readable, so this is its form.
func TestTheStoredForm(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.runs()
	var written string
	for _, row := range w.stored() {
		if text(row[rows.SK]) == "join" {
			written = text(row[rule])
		}
	}
	name, description := "Join", startingRule("join").Description
	want := `{"id":"join","when":"message.arrives","name":"` + name + `","description":"` + description + `",` +
		`"from":{"id":"join","rev":1,"edited":false},"steps":[` +
		`{"run":"findThread","args":{"message":{"ref":"trigger.message"}}},{"if":["findThread.thread","exists"]},` +
		`{"do":"joinThread","args":{"message":{"ref":"trigger.message"},"thread":{"ref":"findThread.thread"}}}]}`
	if written != want {
		t.Errorf("it is\n%s\nand not\n%s", written, want)
	}
	for _, r := range starting() {
		if back := Of(r.engines()); len(back.Steps) != len(r.Steps) || back.Name != r.Name {
			t.Errorf("%s changes on its way to the engine", r.ID)
		}
	}
}

func TestTheOrderAndWhatIsOff(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	off, on := made("off"), made("on")
	off.Enabled, on.Enabled = new(false), new(true)
	other := made("other")
	other.When = "message.sent" // no list has it, and nothing runs it
	w.has(made("z"), off, on, other, made("a"))
	if ids, _ := w.runs(); !slices.Equal(ids, []string{"z", "on", "a"}) {
		t.Errorf("those that run are %q", ids)
	}
	lists, err := Read(t.Context(), w.client, "main", account)
	if err != nil || len(lists) != 4 || lists[0].When != Arrives || len(lists[0].Rules) != 4 || lists[0].Rules[1].IsOn() ||
		lists[1].When != Saved || lists[1].Rules != nil || lists[2].When != TimeComes || lists[2].Rules != nil ||
		lists[3].When != Moved || lists[3].Rules != nil {
		t.Errorf("the lists are %+v, with the error %v", lists, err)
	}

	w.has() // somebody deleted them all, so they aren't copied again
	if ids, _ := w.runs(); len(ids) != 0 {
		t.Errorf("with none, those that run are %q", ids)
	}
}

func TestARuleThatCannotBeRead(t *testing.T) {
	for name, written := range map[string]string{
		"no JSON":         `secret`,
		"nothing":         ``,
		"another form":    `{"id":"bad","steps":"secret"}`,
		"an unknown part": `{"id":"bad","when":"message.arrives","name":"secret","steps":[{"until":"secret"}]}`,
	} {
		w := newWorld(t, dynamotest.Faults{})
		w.has(made("a"), made("bad"), made("b"))
		row := rows.RuleKey(account, "bad")
		row[rule] = rows.Text(written)
		w.put(row)
		var ids []string
		log := said(t, func() { ids, _ = w.runs() })
		if !slices.Equal(ids, []string{"a", "b"}) {
			t.Errorf("%s: those that run are %q", name, ids)
		}
		if !strings.Contains(log, "rule=bad") || strings.Contains(log, "secret") {
			t.Errorf("%s: the log lacks the rule, or has a part of it: %s", name, log)
		}
	}

	w := newWorld(t, dynamotest.Faults{})
	w.has(made("a"))
	w.put(rows.RulesKey(account))
	if log := said(t, func() {
		if ids, _ := w.runs(); len(ids) != 0 {
			t.Errorf("with no order, those that run are %q", ids)
		}
	}); !strings.Contains(log, "order") {
		t.Error("it isn't logged that there is no order")
	}
}

// A change that went by rules that have changed since starts again, and so does the second of two first copies.
func TestTheRulesChangeMeanwhile(t *testing.T) {
	for name, before := range map[string][]Rule{"there are some": {made("a")}, "there is no copy": nil} {
		w := newWorld(t, dynamotest.Faults{})
		if before != nil {
			w.has(before...)
		}
		changed := false
		ids, tries := w.runs(func() {
			if !changed {
				changed = true
				items, err := Items(account, []Rule{made("b")})
				if err != nil {
					t.Fatal(err)
				}
				items[0][rows.Rev] = rows.Text("another")
				if _, err := w.client.PutItem(t.Context(), &dynamodb.PutItemInput{TableName: new("main"), Item: items[0]}); err != nil {
					t.Fatal(err)
				}
				w.put(items[1])
			}
		})
		if !slices.Equal(ids, []string{"b"}) || tries != 2 {
			t.Errorf("%s: after %d tries, those that run are %q", name, tries, ids)
		}
	}
}

func TestAFailedRead(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() })
	client := dynamodb.NewFromConfig(server.Config())
	if _, err := Read(t.Context(), client, "main", account); err == nil {
		t.Error("the lists could be read")
	}
	err := commit.New(client, "main", account, commit.Nobody).Do(t.Context(), func(ctx context.Context, tx *commit.Tx) error {
		_, err := Running(ctx, tx, client, "main", account)
		return errors.Join(err)
	})
	if err == nil {
		t.Error("the rules could be read")
	}
}
