package intake

import (
	"context"
	"maps"
	"reflect"
	"strconv"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// gives keeps what a module gives, each time that a rule runs it, until the test ends.
func gives(t *testing.T, name string) *[]rules.Values {
	t.Helper()
	was, got := modules[name], &[]rules.Values{}
	modules[name] = func(p *placing, ctx context.Context, args rules.Values) (rules.Values, error) {
		values, err := was(p, ctx, args)
		*got = append(*got, maps.Clone(values))
		return values, err
	}
	t.Cleanup(func() { modules[name] = was })
	return got
}

// again runs the rules for messages that are there, as when somebody who hadn't seen them moves their thread.
func (w *world) again(thread, place string, messages ...rows.Item) (after rows.Item) {
	w.Helper()
	client := dynamodb.NewFromConfig(w.aws.Config())
	w.must(commit.New(client, "main", "a1", commit.Nobody).Do(w.Context(), func(ctx context.Context, tx *commit.Tx) error {
		row, err := get(ctx, tx, rows.ThreadKey("a1", thread))
		if err != nil {
			return err
		}
		own, err := ownrules.Running(ctx, tx, client, "main", "a1")
		if err != nil {
			return err
		}
		after, err = PlaceAgain(ctx, tx, own[ownrules.Arrives], "a1", thread, lists.Move(row, place, lists.ByYou, 1), messages, map[string]bool{}, now)
		return err
	}))
	return after
}

// needed is what a move reads of a message's row.
func needed(row rows.Item) rows.Item {
	part := rows.Item{}
	for _, name := range PlaceAgainNeeds {
		if row[name] != nil {
			part[name] = row[name]
		}
	}
	return part
}

// What a rule is told of a message is the same when it comes and when a move runs the rules again.
func TestWhatARuleKnowsOfAMessage(t *testing.T) {
	from := someone(contract.RoleFrom, "ana")
	from.Domains = []string{"mail.madeup.example", "madeup.example"}
	domains := []any{"mail.madeup.example", "madeup.example"}
	capital := someone(contract.RoleTo, "ME")
	for name, c := range map[string]struct {
		change func(*contract.Envelope)
		want   rules.Values
	}{
		"to several": {func(e *contract.Envelope) {
			e.Participants = append(e.Participants, someone(contract.RoleCc, "me"), someone(contract.RoleCc, "ben"), someone(contract.RoleBcc, "cat"), capital)
		}, rules.Values{
			"from": "ana@madeup.example", "domains": domains, "claimedFrom": "ana@madeup.example", "claimedDomains": domains,
			"to": []any{"me@madeup.example", "ben@madeup.example", "cat@madeup.example", "ME@madeup.example"}, "toCount": 4.0,
		}},
		"maybe not from them": {func(e *contract.Envelope) { e.SenderVerified = contract.VerifiedNo }, rules.Values{
			"claimedFrom": "ana@madeup.example", "claimedDomains": domains, "to": []any{"me@madeup.example"}, "toCount": 1.0,
		}},
		"from two": {func(e *contract.Envelope) { e.Participants = append(e.Participants, someone(contract.RoleFrom, "ben")) }, rules.Values{
			"claimedFrom": "ana@madeup.example", "claimedDomains": domains, "to": []any{"me@madeup.example"}, "toCount": 1.0,
		}},
		"no domains": {func(e *contract.Envelope) { e.Participants[0].Domains = nil }, rules.Values{
			"from": "ana@madeup.example", "claimedFrom": "ana@madeup.example", "to": []any{"me@madeup.example"}, "toCount": 1.0,
		}},
		"of a kind that nothing says": {func(e *contract.Envelope) { e.SenderKind = "" }, rules.Values{
			"senderKind": "unknown", "from": "ana@madeup.example", "domains": domains, "claimedFrom": "ana@madeup.example", "claimedDomains": domains,
			"to": []any{"me@madeup.example"}, "toCount": 1.0,
		}},
		"nobody and no subject": {func(e *contract.Envelope) { e.Participants, e.Title = nil, "" }, rules.Values{
			"subject": "", "to": []any{}, "toCount": 0.0,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.has()
			m := said(t, 0, "ana")
			m.envelope.Participants = []contract.Participant{from, someone(contract.RoleTo, "me")}
			c.change(&m.envelope)
			got := gives(t, "message")
			check := func(when, thread string) {
				t.Helper()
				want := rules.Values{"subject": "Title 0", "incoming": true, "suspect": false, "senderKind": "notification"}
				maps.Copy(want, c.want)
				if thread != "" {
					want["thread"] = rules.ID(thread)
				}
				found := (*got)[0]
				maps.DeleteFunc(found, func(_ string, v any) bool { return v == nil })
				if !reflect.DeepEqual(found, want) {
					t.Errorf("%s: it is %v, not %v", when, found, want)
				}
				*got = nil
			}
			row, stored := w.stores(m)
			check("when it comes", "")
			w.again(stored.ThreadID, "archive", needed(row))
			check("at a move", stored.ThreadID)
		})
	}
}

// A move runs the rules again only for where the thread goes. They see the kind of sender that the message has by now.
func TestAMoveLeavesTheKindOfSender(t *testing.T) {
	w := newWorld(t)
	w.has(append([]rules.Rule{{ID: "r", Steps: []rules.Step{sets(map[string]any{"senderKind": "person"})}}}, starting()...)...)
	row, stored := w.stores(said(t, 0, "ana"))
	was := w.rowOf(stored.ThreadID)
	got := gives(t, "message")
	w.has(rules.Rule{ID: "r", Steps: []rules.Step{
		sets(map[string]any{"senderKind": "bulk", "read": true}), {Run: "message", Args: map[string]any{"message": ref("trigger.message")}},
	}})
	after := w.again(stored.ThreadID, "archive", needed(row))
	if kind := (*got)[0]["senderKind"]; kind != "person" {
		t.Errorf("a rule is told %v", kind)
	}
	same(t, "the thread", rows.Item{"newestIn": after[lists.NewestIn], "unread": after["unread"]}, rows.Item{"newestIn": was[lists.NewestIn], "unread": was["unread"]})
}

// A row has only the first of very many, and an exception must not go by those alone.
func TestAMessageToVeryMany(t *testing.T) {
	w := newWorld(t)
	w.has()
	m := said(t, 0, "ana")
	for n := range 150 {
		m.envelope.Participants = append(m.envelope.Participants, someone(contract.RoleCc, "p"+strconv.Itoa(n)))
	}
	got := gives(t, "message")
	row, stored := w.stores(m)
	if (*got)[0]["toCount"] != 152.0 {
		t.Errorf("it is to %v", (*got)[0]["toCount"])
	}
	*got = nil
	w.again(stored.ThreadID, "archive", needed(row))
	if v := (*got)[0]; v["to"] != nil || v["toCount"] != nil || v["from"] != "ana@madeup.example" {
		t.Errorf("at a move it is %v", v)
	}
}

func TestWhatARuleKnowsOfAThread(t *testing.T) {
	w := newWorld(t)
	got := gives(t, "thread")
	message := map[string]any{"message": ref("trigger.message")}
	after(t, rules.After[:2]...)
	w.has(rules.Rule{ID: "r", Steps: []rules.Step{
		{Run: "findThread", Args: message},
		{Run: "thread", Args: map[string]any{"thread": ref("findThread.thread")}},
		{Run: "thread", Args: map[string]any{"thread": id("gone")}},
		{Do: "joinThread", Args: map[string]any{"message": ref("trigger.message"), "thread": ref("findThread.thread")}},
		{Stop: true},
	}})
	check := func(want ...rules.Values) {
		t.Helper()
		for i := range want {
			if !reflect.DeepEqual((*got)[i], want[i]) {
				t.Errorf("the %d. is %v, not %v", i, (*got)[i], want[i])
			}
		}
		*got = nil
	}
	_, first := w.stores(said(t, 0, "ana"))
	check(rules.Values{"id": (*got)[0]["id"], "labels": []any{}, "hasUnread": false}, rules.Values{})

	row := w.rowOf(first.ThreadID)
	row["unread"] = boolean(true)
	w.put(lists.PutOn(lists.PutOn(row, "lb_b", lists.ByYou, 1), "flagged", lists.ByYou, 1))
	stored, _ := w.stores(said(t, 1, "ben"))
	is := rules.Values{"id": rules.ID(first.ThreadID), "place": rules.ID("inbox"), "labels": []any{rules.ID("flagged"), rules.ID("lb_b")}, "hasUnread": true}
	from := maps.Clone(is)
	from["onlyFrom"] = "ana@madeup.example"
	check(from, rules.Values{})

	// At a move, a message that somebody hadn't seen counts itself.
	*got = nil
	w.has(rules.Rule{ID: "r", Steps: []rules.Step{{Run: "thread", Args: map[string]any{"thread": id(first.ThreadID)}}}})
	w.again(first.ThreadID, "inbox", needed(stored))
	check(is)
}

// A thread is read before a message comes that is itself unread.
func TestAMessageIsAsideFromItsThread(t *testing.T) {
	w := newWorld(t)
	_, first := w.stores(said(t, 0, "ana"))
	row := w.rowOf(first.ThreadID)
	row["unread"] = boolean(false)
	w.put(row)
	got := gives(t, "thread")
	_, next := w.stores(said(t, 1, "ana"))
	w.isRead(next, false, false)
	for _, values := range *got {
		if values["hasUnread"] == true {
			t.Error("a rule was told that something else is unread")
		}
	}
}
