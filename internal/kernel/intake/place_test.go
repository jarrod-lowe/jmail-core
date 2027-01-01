package intake

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/unread"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// stores uploads and commits the message, and gives its row and where it is.
func (w *world) stores(m *message) (rows.Item, Committed) {
	w.Helper()
	w.upload(m)
	got := w.commit(m)
	for _, item := range w.rows("M#" + got.MessageID) {
		return item, got
	}
	w.Fatal("the message isn't there")
	return nil, got
}

// movedTo puts a thread in a place, as somebody would. The lists aren't right after it.
func (w *world) movedTo(thread, place string) {
	w.Helper()
	w.put(lists.Move(w.rowOf(thread), place, lists.ByYou, 1))
}

// isIn checks where a thread is, who put it there, and from where.
func (w *world) isIn(thread, place, by, from string) {
	w.Helper()
	want := rows.Item{"by": rows.Text(by), "at": rows.Number(now.UnixMilli())}
	if by == lists.ByYou {
		want["at"] = rows.Number(1)
	}
	if from != "" {
		want["from"] = rows.Text(from)
	}
	same(w.T, "the place of the thread", fields(w.rowOf(thread)["labels"]), rows.Item{place: mapValue(want)})
}

// decided checks which rules chose the message's thread and place.
func decided(t *testing.T, message rows.Item, thread, place string) {
	t.Helper()
	if got := [2]string{text(message[threadBy]), text(message[placeBy])}; got != [2]string{thread, place} {
		t.Errorf("the thread and the place were chosen by %q, not by %q and %q", got, thread, place)
	}
}

// has gives the account these rules, in place of those that it had.
func (w *world) has(list ...rules.Rule) {
	w.Helper()
	all := make([]ownrules.Rule, len(list))
	for i, r := range list {
		r.When = ownrules.Arrives
		all[i] = ownrules.Of(r)
	}
	w.hasStored(all...)
}

func (w *world) hasStored(all ...ownrules.Rule) {
	w.Helper()
	items, err := ownrules.Items("a1", all)
	w.must(err)
	for _, item := range items {
		item[rows.Rev] = rows.Text(rand.Text())
		w.put(item)
	}
}

// after has these rules in place of core's own, until the test ends.
func after(t *testing.T, instead ...rules.Rule) {
	t.Helper()
	was := rules.After
	rules.After = instead
	t.Cleanup(func() { rules.After = was })
}

// starting are the rules for a message that arrives that an account starts with.
func starting() []rules.Rule {
	var list []rules.Rule
	for _, r := range rules.Starting {
		if r.When == ownrules.Arrives {
			list = append(list, r.Rule)
		}
	}
	return list
}

func ref(name string) any { return map[string]any{"ref": name} }
func id(name string) any  { return map[string]any{"id": name} }

func isStarting(label string) bool {
	return slices.ContainsFunc(ownlabels.Starting, func(l ownlabels.StartingLabel) bool { return l.ID == label })
}

// Every module, action, place, thread and label that core's rules name is one that there is.
func TestCoresRulesNameWhatThereIs(t *testing.T) {
	for _, r := range slices.Concat(starting(), rules.After) {
		var ids func(value any)
		ids = func(value any) {
			switch v := value.(type) {
			case []any:
				for _, one := range v {
					ids(one)
				}
			case map[string]any:
				if name, ok := v["id"].(string); ok && !labels.IsPlace(name) && name != ownrules.NewThread && !isStarting(name) {
					t.Errorf("%s names %s, which is nothing", r.ID, name)
				}
			}
		}
		for _, s := range r.Steps {
			if s.Run != "" && modules[s.Run] == nil || s.Do != "" && actions[s.Do] == nil {
				t.Errorf("%s has a step %s%s, which there isn't", r.ID, s.Run, s.Do)
			}
			ids(s.If)
			for _, value := range s.Args {
				ids(value)
			}
		}
	}
}

func TestTheRuleSuspectMail(t *testing.T) {
	w := newWorld(t)
	m := said(t, 0, "ana")
	m.envelope.Variables[contract.VariableSuspect] = true
	row, got := w.stores(m)
	decided(t, row, "suspect-mail", "suspect-mail")
	w.isIn(got.ThreadID, "spam", "suspect-mail", "")
	w.checkLists(map[string]month{"spam 2026-12": {1, 1}})
	if keys := w.rows("K#"); len(keys) != 0 {
		t.Errorf("it has %d keys", len(keys))
	}
}

func TestTheRulesJoinAndRepliesToYou(t *testing.T) {
	for _, c := range []struct {
		direction contract.Direction
		audience  contract.Audience
		by        string
	}{
		{contract.DirectionIn, contract.AudienceParticipants, "join"},
		{contract.DirectionOut, contract.AudienceParticipants, "replies-to-you"},
		{contract.DirectionOut, contract.AudienceAccount, "join"}, // a note isn't writing to anybody
	} {
		w := newWorld(t)
		was := madeUpType
		madeUpType.Audience = c.audience
		first := said(t, 0, "me")
		first.envelope.Direction = c.direction
		firstRow, started := w.stores(first)
		if c.direction == contract.DirectionOut { // no rule but core's own runs for it
			decided(t, firstRow, "core", "core")
		} else {
			decided(t, firstRow, "join", "core")
		}
		row, got := w.stores(said(t, 1, "ben"))
		madeUpType = was
		if got.ThreadID != started.ThreadID {
			t.Error("the answer is in another thread")
		}
		decided(t, row, c.by, "") // it is in the inbox already
	}
}

// Which rule moves a thread that new mail joins, from each place, and where to.
func TestTheRulesAnswersAndBackAgain(t *testing.T) {
	for place, want := range map[string]struct{ to, by, toIfAutomatic, byIfAutomatic string }{
		"inbox":   {"inbox", "", "inbox", ""},
		"now":     {"now", "", "now", ""},
		"listen":  {"now", "answers", "listen", ""},
		"desk":    {"now", "answers", "desk", ""},
		"think":   {"now", "answers", "think", ""},
		"day":     {"now", "answers", "day", ""},
		"archive": {"inbox", "back-again", "inbox", "back-again"},
		"trash":   {"inbox", "back-again", "inbox", "back-again"},
	} {
		for _, automatic := range []bool{false, true} {
			t.Run(place, func(t *testing.T) {
				w := newWorld(t)
				_, first := w.stores(said(t, 0, "ana"))
				w.movedTo(first.ThreadID, place)
				reply := said(t, 1, "ben")
				reply.envelope.Variables[contract.VariableAutomatic] = automatic
				row, got := w.stores(reply)
				if got.ThreadID != first.ThreadID {
					t.Error("it is in another thread")
				}
				to, by := want.to, want.by
				if automatic {
					to, by = want.toIfAutomatic, want.byIfAutomatic
				}
				decided(t, row, "join", by)
				if by == "" {
					from := "inbox"
					if place == "inbox" {
						from = ""
					}
					w.isInAsBefore(got.ThreadID, to, from)
				} else {
					w.isIn(got.ThreadID, to, by, place)
				}
			})
		}
	}
}

// isInAsBefore checks that a thread is still where somebody put it.
func (w *world) isInAsBefore(thread, place, from string) {
	w.Helper()
	entry := fields(fields(w.rowOf(thread)["labels"])[place])
	if text(entry["by"]) != lists.ByYou || text(entry["from"]) != from && from != "" {
		w.Errorf("the thread isn't in %s as somebody put it", place)
	}
}

// unverified is a message whose type can't vouch for who sent it.
func unverified(m *message) *message {
	m.envelope.SenderVerified = contract.VerifiedUnknown
	return m
}

// Only more from the one sender of a thread in spam joins it. So nobody can hide somebody else's mail there.
func TestTheRuleMoreSpam(t *testing.T) {
	others := func(m *message) *message {
		m.envelope.Participants = append(m.envelope.Participants, someone(contract.RoleFrom, "ben"))
		return m
	}
	mine := said(t, 1, "me")
	mine.envelope.Direction = contract.DirectionOut
	mine.envelope.Threading.Joins = nil
	for name, c := range map[string]struct {
		there []*message // all in one thread, which is then put in spam
		next  *message
		joins bool
	}{
		"from the same sender":            {[]*message{said(t, 0, "ana")}, said(t, 1, "ana"), true},
		"another one":                     {[]*message{said(t, 0, "ana"), said(t, 1, "ana")}, said(t, 2, "ana"), true},
		"from somebody else":              {[]*message{said(t, 0, "ana")}, said(t, 1, "ben"), false},
		"maybe not from them":             {[]*message{said(t, 0, "ana")}, unverified(said(t, 1, "ana")), false},
		"from them and another":           {[]*message{said(t, 0, "ana")}, others(said(t, 1, "ana")), false},
		"the first may not be from them":  {[]*message{unverified(said(t, 0, "ana"))}, said(t, 1, "ana"), false},
		"a later one may not be":          {[]*message{said(t, 0, "ana"), unverified(said(t, 1, "ana"))}, said(t, 2, "ana"), false},
		"somebody else is in it":          {[]*message{said(t, 0, "ana"), said(t, 1, "ben")}, said(t, 2, "ana"), false},
		"somebody else came first":        {[]*message{said(t, 1, "ben"), said(t, 0, "ana")}, said(t, 2, "ana"), false},
		"what you wrote there is no mail": {[]*message{mine, said(t, 2, "ana")}, said(t, 3, "ana"), true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			var there Committed
			for i, m := range c.there {
				_, got := w.stores(m)
				if i > 0 && got.ThreadID != there.ThreadID {
					t.Fatal("there are two threads")
				}
				there = got
			}
			w.movedTo(there.ThreadID, "spam")
			row, got := w.stores(c.next)
			if (got.ThreadID == there.ThreadID) != c.joins {
				t.Fatalf("whether it joined isn't %t", c.joins)
			}
			if c.joins {
				decided(t, row, "more-spam", "")
				w.isInAsBefore(got.ThreadID, "spam", "inbox")
				if unread, _ := w.rowOf(got.ThreadID)["unread"].(*types.AttributeValueMemberBOOL); unread == nil || !unread.Value {
					t.Error("the thread is read")
				}
				return
			}
			decided(t, row, "join", "core")
			w.isIn(got.ThreadID, "inbox", "core", "")
			// The conversation goes on in the new thread, whoever writes next.
			for n, from := range []string{"ana", "ben"} {
				m := said(t, 5+n, from)
				m.envelope.Threading.Joins = []string{c.next.envelope.Threading.Own, "k0"}
				if _, after := w.stores(m); after.ThreadID != got.ThreadID {
					t.Errorf("the next one, from %s, is in another thread", from)
				}
			}
		})
	}
}

// Two addresses can look alike to a rule, and be two people's.
func TestMoreSpamFromAnotherAddressLikeIt(t *testing.T) {
	for name, change := range map[string]func(*contract.Address){
		"of another kind":     func(a *contract.Address) { a.Kind = "other" },
		"with other capitals": func(a *contract.Address) { a.Value = strings.ToUpper(a.Value) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			_, first := w.stores(said(t, 0, "ana"))
			w.movedTo(first.ThreadID, "spam")
			next := said(t, 1, "ana")
			change(&next.envelope.Participants[0].Address)
			if _, got := w.stores(next); got.ThreadID == first.ThreadID {
				t.Error("it joined the thread in spam")
			}
		})
	}
}

// Somebody else's mail joins a thread that isn't in spam, if its keys lead to one of each.
func TestAThreadInSpamIsTheLastChoice(t *testing.T) {
	w := newWorld(t)
	_, spam := w.stores(said(t, 0, "ana"))
	w.movedTo(spam.ThreadID, "spam")
	other := said(t, 1, "ana")
	other.envelope.Threading.Joins = nil
	_, live := w.stores(other)
	last := said(t, 2, "ana")
	last.envelope.Threading.Joins = []string{"k0", "k1"}
	row, got := w.stores(last)
	if got.ThreadID != live.ThreadID {
		t.Error("it isn't in the thread in the inbox")
	}
	decided(t, row, "join", "")
}

// A thread from before core kept whom its mail is from takes none in spam.
func TestAnOlderThreadInSpam(t *testing.T) {
	w := newWorld(t)
	_, first := w.stores(said(t, 0, "ana"))
	row := w.rowOf(first.ThreadID)
	delete(row, onlyFrom)
	w.put(row)
	_, again := w.stores(said(t, 1, "ana"))
	w.movedTo(again.ThreadID, "spam")
	if _, got := w.stores(said(t, 2, "ana")); got.ThreadID == first.ThreadID {
		t.Error("it joined the thread in spam")
	}
}

// Core's own rules run whatever the others did, and each does what its name says.
func TestCoresOwnRules(t *testing.T) {
	w := newWorld(t)
	w.has()
	row, got := w.stores(said(t, 0, "ana"))
	decided(t, row, "core", "core")
	w.isIn(got.ThreadID, "inbox", "core", "")

	message := map[string]any{"message": ref("trigger.message")}
	only := rules.Rule{ID: "only-join", Steps: []rules.Step{
		{Run: "findThread", Args: message},
		{Do: "joinThread", Args: map[string]any{"message": ref("trigger.message"), "thread": ref("findThread.thread")}},
		{Stop: true},
	}}
	w.has(only)
	w.movedTo(got.ThreadID, "archive")
	row, _ = w.stores(said(t, 1, "ben"))
	decided(t, row, "only-join", "")
	w.movedTo(got.ThreadID, "trash")
	row, _ = w.stores(said(t, 2, "ben"))
	decided(t, row, "only-join", "core")
	w.isIn(got.ThreadID, "inbox", "core", "trash")

	// A rule that chose the trash wins, even if the thread was there.
	w.movedTo(got.ThreadID, "trash")
	only.Steps[2] = rules.Step{Do: "moveThread", Args: map[string]any{"thread": ref("joinThread.thread"), "place": id("trash")}}
	w.has(only)
	row, _ = w.stores(said(t, 3, "ben"))
	decided(t, row, "only-join", "")
	w.isInAsBefore(got.ThreadID, "trash", "")
}

// The safety checks are core's, so these hold whatever a rule says.
func TestWhatNoRuleCanDo(t *testing.T) {
	join := func(thread any) rules.Step {
		return rules.Step{Do: "joinThread", Args: map[string]any{"message": ref("trigger.message"), "thread": thread}}
	}
	move := func(thread, place any) rules.Step {
		return rules.Step{Do: "moveThread", Args: map[string]any{"thread": thread, "place": place}}
	}
	for name, c := range map[string]struct {
		was       string // the place of the thread that is there
		suspect   bool
		steps     func(there string) []rules.Step
		joins     bool
		thread    string // the rule that chose it
		place, by string
	}{
		"join a thread": {"inbox", false, func(there string) []rules.Step { return []rules.Step{join(id(there))} }, true, "r", "inbox", ""},
		"suspect mail joins one": {"inbox", true, func(there string) []rules.Step { return []rules.Step{join(id(there))} },
			false, "core", "inbox", "core"},
		// This is no safety check: a rule may (the owner, 2026-12-31).
		"join one in spam": {"spam", false, func(there string) []rules.Step { return []rules.Step{join(id(there))} }, true, "r", "spam", ""},
		"suspect mail joins one in spam": {"spam", true, func(there string) []rules.Step { return []rules.Step{join(id(there))} },
			false, "core", "inbox", "core"},
		"join one that isn't there": {"inbox", false, func(string) []rules.Step { return []rules.Step{join(id("gone"))} },
			false, "core", "inbox", "core"},
		"the first join counts": {"inbox", false, func(there string) []rules.Step {
			return []rules.Step{join(id("gone")), join(id(there)), join(id("new"))}
		},
			true, "r", "inbox", ""},
		"move another thread": {"inbox", false, func(there string) []rules.Step { return []rules.Step{join(id("new")), move(id(there), id("archive"))} },
			false, "r", "inbox", "core"},
		"move before it is in one": {"inbox", false, func(there string) []rules.Step { return []rules.Step{move(id(there), id("archive")), join(id(there))} },
			true, "r", "inbox", ""},
		"move to what isn't a place": {"inbox", false, func(there string) []rules.Step {
			return []rules.Step{join(id(there)), move(ref("joinThread.thread"), id("unread"))}
		},
			true, "r", "inbox", ""},
		"the first move counts": {"inbox", false, func(there string) []rules.Step {
			return []rules.Step{join(id(there)), move(id(there), id("nowhere")), move(id(there), id("archive")), move(id(there), id("trash"))}
		}, true, "r", "archive", "r"},
		"suspect mail is left in the inbox": {"inbox", true, func(string) []rules.Step { return []rules.Step{join(id("new"))} },
			false, "r", "inbox", "core"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			other := newMessage(t)
			other.envelope.DedupeKey, other.envelope.Threading.Own = "other", "other"
			_, there := w.stores(other)
			w.movedTo(there.ThreadID, c.was)
			keys := len(w.rows("K#"))
			w.has(rules.Rule{ID: "r", Steps: c.steps(there.ThreadID)})
			m := said(t, 0, "ana")
			m.envelope.Variables[contract.VariableSuspect] = c.suspect
			row, got := w.stores(m)
			if (got.ThreadID == there.ThreadID) != c.joins {
				t.Errorf("whether it joined isn't %t", c.joins)
			}
			decided(t, row, c.thread, c.by)
			if place := lists.Place(w.rowOf(got.ThreadID)); place != c.place {
				t.Errorf("it is in %s, not %s", place, c.place)
			}
			if !c.joins && lists.Place(w.rowOf(there.ThreadID)) != c.was {
				t.Error("the other thread moved")
			}
			if had := len(w.rows("K#")) > keys; had == c.suspect {
				t.Errorf("whether it has keys is %t", had)
			}
		})
	}
}

func marks(read bool) rules.Step {
	return rules.Step{Do: "setMessage", Args: map[string]any{"message": ref("trigger.message"), "read": read}}
}

// isRead checks whether a message is read, and whether its thread is.
func (w *world) isRead(stored Committed, message, thread bool) {
	w.Helper()
	row := w.rowOf(stored.ThreadID)
	for _, one := range w.rows("M#" + stored.MessageID) {
		at, err := time.Parse(time.RFC3339Nano, text(one["sortAt"]))
		w.must(err)
		if unread.Is(row, rows.Position(at, stored.MessageID), numberOf(one[arrived])) == message {
			w.Errorf("whether the message is read isn't %t", message)
		}
	}
	same(w.T, "whether the thread is unread", rows.Item{"unread": row["unread"]}, rows.Item{"unread": boolean(!thread)})
}

// A message that comes late is one that nobody has seen, whatever its time.
func TestTheRuleNewMailIsUnread(t *testing.T) {
	w := newWorld(t)
	_, first := w.stores(said(t, 1, "ana"))
	w.isRead(first, false, false)
	row := w.rowOf(first.ThreadID)
	unread.Numbers(nil).Save(row)
	w.put(row)
	late := said(t, 0, "ben")
	late.envelope.Threading.Weak = nil
	_, got := w.stores(late)
	if got.ThreadID != first.ThreadID {
		t.Fatal("it is in another thread")
	}
	w.isRead(got, false, false)
	w.isRead(first, true, false)

	mine := said(t, 2, "me")
	mine.envelope.Direction = contract.DirectionOut
	_, own := w.stores(mine)
	w.isRead(own, true, true)
}

// A rule can mark mail read. That never hides something else that is unread, and the first rule to choose decides.
func TestARuleThatMarksRead(t *testing.T) {
	w := newWorld(t)
	was := starting()
	alone := rules.Rule{ID: "r", Steps: []rules.Step{marks(true), marks(false)}}
	w.has(append([]rules.Rule{alone}, was...)...)
	_, first := w.stores(said(t, 0, "ana"))
	w.isRead(first, true, true)
	_, newer := w.stores(said(t, 4, "ana"))
	w.isRead(newer, true, true)
	if newer.ThreadID != first.ThreadID {
		t.Fatal("it is in another thread")
	}

	w.has(was...)
	_, second := w.stores(said(t, 1, "ana"))
	if second.ThreadID != first.ThreadID {
		t.Fatal("it is in another thread")
	}
	w.isRead(second, false, false)

	w.has(append([]rules.Rule{alone}, was...)...)
	_, third := w.stores(said(t, 2, "ana"))
	w.isRead(third, true, false)
	w.isRead(second, false, false)
	if after := w.rowOf(first.ThreadID); !strings.HasSuffix(text(after[lastIn]), "#"+third.MessageID) || w.number(after[arrived]).Int64() != 4 {
		t.Error("the message that is read has no number, or isn't the last that came in")
	}

	w.has(append([]rules.Rule{{ID: "other", Steps: []rules.Step{
		{Do: "setMessage", Args: map[string]any{"message": id(first.MessageID), "read": true}},
		{Do: "setMessage", Args: map[string]any{"message": ref("trigger.message"), "read": "yes"}},
		marks(true),
	}}}, was...)...)
	_, fourth := w.stores(said(t, 3, "ana"))
	w.isRead(fourth, false, false) // another message isn't the rule's, and what it doesn't know ends it
	if got := unread.Of(w.rowOf(first.ThreadID)); !slices.Equal(got, unread.Numbers{{From: 3, To: 3}, {From: 5, To: 5}}) {
		t.Errorf("the unread messages are %v", got)
	}
}

// A thread that was unread before step 5.6 is unread because of its last message. That stays so when another comes in, also
// if that is read. A message from before step 5.4 has no number, and gets one then.
func TestAMessageInAnUnreadThreadFromBeforeThis(t *testing.T) {
	for _, read := range []bool{false, true} {
		for _, numbered := range []bool{false, true} {
			t.Run(fmt.Sprintf("read %t, numbered %t", read, numbered), func(t *testing.T) {
				w := newWorld(t)
				_, first := w.stores(said(t, 0, "ana"))
				_, second := w.stores(said(t, 1, "ana"))
				id := first.ThreadID
				if !numbered {
					for _, row := range append(w.rows("M#"), w.rows("T#")...) {
						delete(row, arrived)
						w.put(row)
					}
				}
				row := w.rowOf(id)
				unread.Numbers(nil).Save(row)
				row["unread"] = boolean(true)
				w.put(row)
				w.isRead(first, true, false)
				w.isRead(second, false, false)

				if read {
					w.has(append([]rules.Rule{{ID: "r", Steps: []rules.Step{marks(true)}}}, starting()...)...)
				}
				_, third := w.stores(said(t, 2, "ana"))
				w.isRead(first, true, false)
				w.isRead(second, false, false)
				w.isRead(third, read, false)
				for _, row := range append(w.rows("M#"+second.MessageID), w.rows("T#"+id)...) {
					if isOf := text(row[rows.PK]) + text(row[rows.SK]); strings.Contains(isOf, second.MessageID) && numberOf(row[arrived]) != 2 {
						t.Error("the second message isn't number 2 in one of its rows")
					}
				}
			})
		}
	}
}

func sets(fields map[string]any) rules.Step {
	args := map[string]any{"message": ref("trigger.message")}
	maps.Copy(args, fields)
	return rules.Step{Do: "setMessage", Args: args}
}

// The first rule to set each field decides about that one. Its kind of sender replaces the type's guess.
func TestARuleThatSetsTheKindOfSender(t *testing.T) {
	person, bulk, both := map[string]any{"senderKind": "person"}, map[string]any{"senderKind": "bulk"}, map[string]any{"read": true, "senderKind": "bulk"}
	for name, c := range map[string]struct {
		fields []map[string]any // one for each rule
		kind   contract.SenderKind
		read   bool
	}{
		"none":                     {nil, contract.SenderNotification, false},
		"one":                      {[]map[string]any{person}, contract.SenderPerson, false},
		"both at once":             {[]map[string]any{both}, contract.SenderBulk, true},
		"the first counts":         {[]map[string]any{person, bulk}, contract.SenderPerson, false},
		"each field by itself":     {[]map[string]any{person, both}, contract.SenderPerson, true},
		"the other way round":      {[]map[string]any{{"read": false}, both}, contract.SenderBulk, false},
		"unknown is a choice too":  {[]map[string]any{{"senderKind": "unknown"}, bulk}, contract.SenderUnknown, false},
		"a kind that there isn't":  {[]map[string]any{{"read": true, "senderKind": "robot"}, bulk}, contract.SenderBulk, false},
		"an ID is no kind":         {[]map[string]any{{"read": true, "senderKind": id("person")}}, contract.SenderNotification, false},
		"a read that can't be":     {[]map[string]any{{"read": "yes", "senderKind": "person"}}, contract.SenderNotification, false},
		"nothing to set":           {[]map[string]any{{}, person}, contract.SenderPerson, false},
		"it isn't the rule's mail": {[]map[string]any{{"message": id("another"), "senderKind": "person"}}, contract.SenderNotification, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			var all []rules.Rule
			for i, fields := range c.fields {
				all = append(all, rules.Rule{ID: "r" + strconv.Itoa(i), Steps: []rules.Step{sets(fields)}})
			}
			w.has(append(all, starting()...)...)
			row, got := w.stores(said(t, 0, "ana"))
			w.isRead(got, c.read, c.read)
			if kind, is := lists.Sender(mapValue(row)); kind != c.kind || !reflect.DeepEqual(is, about(0)) {
				t.Errorf("the message is of the kind %s, about %+v", kind, is)
			}
			if kind, is := lists.Sender(w.rowOf(got.ThreadID)[lists.NewestIn]); kind != c.kind || !reflect.DeepEqual(is, about(0)) {
				t.Errorf("the thread is of the kind %s, about %+v", kind, is)
			}
		})
	}
}

// When a change has to start over, the rules see what the type said, and not what they set the time before.
func TestTheKindOfSenderWhenACommitStartsOver(t *testing.T) {
	w := newWorld(t)
	was, kinds := modules["message"], []any{}
	modules["message"] = func(p *placing, ctx context.Context, args rules.Values) (rules.Values, error) {
		if len(kinds) == 0 { // the rules change meanwhile
			_, err := w.ruleChanger().Change(ctx, "other", ownrules.Change{Name: new("Another name")})
			w.must(err)
		}
		values, err := was(p, ctx, args)
		kinds = append(kinds, values["senderKind"])
		return values, err
	}
	defer func() { modules["message"] = was }()
	message := map[string]any{"message": ref("trigger.message")}
	w.hasStored(
		ownrules.Rule{ID: "mine", When: ownrules.Arrives, Name: "Mine", Steps: []ownrules.Step{
			{Run: "message", Args: message}, {If: []any{"message.senderKind", "is", []any{"notification"}}},
			{Do: "setMessage", Args: map[string]any{"message": ref("trigger.message"), "senderKind": "person"}},
		}},
		ownrules.Rule{ID: "other", When: ownrules.Arrives, Name: "Other", Steps: []ownrules.Step{{Run: "message", Args: message}}},
	)
	row, _ := w.stores(said(t, 0, "ana"))
	first := len(slices.DeleteFunc(slices.Clone(kinds), func(kind any) bool { return kind != "notification" }))
	if first != 2 || text(row["senderKind"]) != "person" {
		t.Errorf("the rules saw %v, and the kind is %s", kinds, text(row["senderKind"]))
	}
}

// Mail that a rule starts a thread in spam with has no keys either, though its type didn't suspect it.
func TestSpamByARuleHasNoKeys(t *testing.T) {
	w := newWorld(t)
	w.has(rules.Rule{ID: "r", Steps: []rules.Step{
		{Do: "joinThread", Args: map[string]any{"thread": id("new")}},
		{Do: "moveThread", Args: map[string]any{"thread": ref("joinThread.thread"), "place": id("spam")}},
	}})
	_, got := w.stores(said(t, 0, "ana"))
	w.isIn(got.ThreadID, "spam", "r", "")
	if keys := w.rows("K#"); len(keys) != 0 {
		t.Errorf("it has %d keys", len(keys))
	}
}

// Whatever is wrong with the rules, the message is stored where it is seen.
func TestTheRulesCrash(t *testing.T) {
	modules["crash"] = func(*placing, context.Context, rules.Values) (rules.Values, error) { panic("made up") }
	defer delete(modules, "crash")
	crash := rules.Rule{ID: "crash", Steps: []rules.Step{{Run: "crash"}}}
	joins := starting()[slices.IndexFunc(starting(), func(r rules.Rule) bool { return r.ID == "join" })]
	broken := rules.Rule{ID: "broken", Steps: []rules.Step{{Do: "nothing"}}}
	for name, c := range map[string]struct {
		starting, after []rules.Rule
		sameThread      bool
		thread          string
	}{
		"below a rule that joined":  {[]rules.Rule{joins, crash}, rules.After, true, "join"},
		"above it":                  {[]rules.Rule{crash, joins}, rules.After, false, "core"},
		"core's own":                {[]rules.Rule{joins}, []rules.Rule{crash}, false, "core"},
		"core's own do nothing":     {nil, nil, false, "core"},
		"a broken rule is no crash": {[]rules.Rule{broken, joins}, rules.After, true, "join"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			_, first := w.stores(said(t, 0, "ana"))
			w.has(c.starting...)
			after(t, c.after...)
			row, got := w.stores(said(t, 1, "ben"))
			if (got.ThreadID == first.ThreadID) != c.sameThread {
				t.Errorf("whether it joined isn't %t", c.sameThread)
			}
			w.isRead(got, false, false)
			if text(row[threadBy]) != c.thread || lists.Place(w.rowOf(got.ThreadID)) != "inbox" {
				t.Error("it isn't in the inbox, or its thread was chosen by something else")
			}
		})
	}
}

// If core's own rules crash, nothing that the rules above them decided about the message counts.
func TestACrashLeavesTheMessageAsItCame(t *testing.T) {
	modules["crash"] = func(*placing, context.Context, rules.Values) (rules.Values, error) { panic("made up") }
	defer delete(modules, "crash")
	after(t, rules.Rule{ID: "crash", Steps: []rules.Step{{Run: "crash"}}})
	w := newWorld(t)
	w.has(rules.Rule{ID: "r", Steps: []rules.Step{sets(map[string]any{"read": true, "senderKind": "person"})}})
	row, got := w.stores(said(t, 0, "ana"))
	w.isRead(got, false, false)
	if kind := text(row["senderKind"]); kind != "notification" {
		t.Errorf("it is of the kind %s", kind)
	}
}

// A thread that somebody moves, with mail that they hadn't seen, is then where it is seen too.
func TestTheRulesCrashOnAMove(t *testing.T) {
	modules["crash"] = func(*placing, context.Context, rules.Values) (rules.Values, error) { panic("made up") }
	defer delete(modules, "crash")
	after(t, rules.Rule{ID: "crash", Steps: []rules.Step{{Run: "crash"}}})
	w := newWorld(t)
	row, stored := w.stores(said(t, 0, "ana"))
	client := dynamodb.NewFromConfig(w.aws.Config())
	err := commit.New(client, "main", "a1", commit.Nobody).Do(t.Context(), func(ctx context.Context, tx *commit.Tx) error {
		thread, err := get(ctx, tx, rows.ThreadKey("a1", stored.ThreadID))
		if err != nil {
			return err
		}
		after, err := PlaceAgain(ctx, tx, nil, "a1", stored.ThreadID, lists.Move(thread, "archive", lists.ByYou, 1), []rows.Item{row}, map[string]bool{}, time.UnixMilli(2))
		if place := lists.Place(after); err == nil && place != "inbox" {
			t.Errorf("it is in %s", place)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
}

// A thread whose time has come keeps its timer, as the change isn't made.
func TestTheRulesCrashWhenTimeComes(t *testing.T) {
	was := modules["thread"]
	modules["thread"] = func(*placing, context.Context, rules.Values) (rules.Values, error) { panic("made up") }
	defer func() { modules["thread"] = was }()
	looks := rules.Rule{ID: "r", Steps: []rules.Step{{Run: "thread", Args: map[string]any{"thread": ref("trigger.thread")}}}}
	row := lists.WithTimer(rows.Item{}, &lists.Timer{At: time.UnixMilli(1), By: lists.ByYou})
	if after, err := AtItsTime(t.Context(), nil, ownrules.Lists{ownrules.TimeComes: {looks}}, "a1", "t", row, time.UnixMilli(1)); err == nil || after != nil {
		t.Errorf("it gives %v, with the error %v", after, err)
	}
}

// If a row can't be read, the message isn't stored in the wrong place. The type tries again.
func TestARuleThatCannotRead(t *testing.T) {
	failed := errors.New("made up")
	was := modules["findThread"]
	modules["findThread"] = func(*placing, context.Context, rules.Values) (rules.Values, error) { return nil, failed }
	defer func() { modules["findThread"] = was }()
	w := newWorld(t)
	m := said(t, 0, "ana")
	w.upload(m)
	if _, err := w.intake.Commit(t.Context(), commit.Nobody, madeUpType, m.envelope); !errors.Is(err, failed) {
		t.Errorf("the error is %v", err)
	}
	if n := len(w.rows("T#")); n != 0 {
		t.Errorf("there are %d rows of threads", n)
	}
}

// An account from before each had its own rules gets them with its first message, and what is said of it is as before.
func TestTheFirstMessageBringsTheRules(t *testing.T) {
	w := newWorld(t)
	mine := said(t, 0, "me")
	mine.envelope.Direction = contract.DirectionOut
	w.stores(mine)
	if n := len(w.rows("RULES")); n != len(rules.Starting)+1 {
		t.Errorf("a message of the account's own that starts a thread brought %d rows of rules", n)
	}
	row, _ := w.stores(said(t, 1, "ana"))
	decided(t, row, "join", "")
	if n := len(w.rows("RULES")); n != len(rules.Starting)+1 {
		t.Errorf("there are %d rows of rules", n)
	}
	revs := func() (all []string) {
		for _, item := range w.rows("RULES") {
			all = append(all, text(item[rows.SK])+text(item[rows.Rev]))
		}
		slices.Sort(all)
		return all
	}
	before := revs()
	w.stores(said(t, 2, "ana"))
	if !slices.Equal(revs(), before) {
		t.Error("the next message wrote them again")
	}
}

func TestTwoFirstMessagesAtOnce(t *testing.T) {
	w := newWorld(t)
	var both [2]*message
	for i := range both {
		both[i] = said(t, i, "ana")
		w.upload(both[i])
	}
	var group sync.WaitGroup
	for _, m := range both {
		group.Go(func() {
			if _, err := w.intake.Commit(t.Context(), commit.Nobody, madeUpType, m.envelope); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if n := len(w.rows("RULES")); n != len(rules.Starting)+1 {
		t.Errorf("there are %d rows of rules", n)
	}
	if n := len(w.rows("M#")); n != 2 {
		t.Errorf("there are %d messages", n)
	}
}

func TestARuleThatIsOff(t *testing.T) {
	w := newWorld(t)
	_, got := w.stores(said(t, 0, "ana"))
	w.movedTo(got.ThreadID, "archive")
	var all []ownrules.Rule
	for _, r := range starting() {
		one := ownrules.Of(r)
		if r.ID == "back-again" {
			one.Enabled = new(false)
		}
		all = append(all, one)
	}
	w.hasStored(all...)
	row, _ := w.stores(said(t, 1, "ben"))
	decided(t, row, "join", "")
	w.isInAsBefore(got.ThreadID, "archive", "")
}
