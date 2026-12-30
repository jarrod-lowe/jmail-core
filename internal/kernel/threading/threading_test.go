package threading

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	me   = "me@madeup.example"
	ana  = "ana@madeup.example"
	ben  = "ben@madeup.example"
	carl = "carl@madeup.example"
)

var start = time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)

// world is an account in a made-up DynamoDB. It holds me@madeup.example.
type world struct {
	*testing.T
	client *dynamodb.Client
	count  int
	inSpam string // the thread in spam that the last message's keys led to
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{T: t, client: dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())}
	w.own(me)
	return w
}

func (w *world) own(address string) {
	w.Helper()
	w.put(rows.Item{rows.PK: rows.Text(rows.OwnPartition("a1")), rows.SK: rows.Text("madeup#" + address)})
}

func (w *world) put(item rows.Item) {
	w.Helper()
	if _, err := w.client.PutItem(w.Context(), &dynamodb.PutItemInput{TableName: aws.String("main"), Item: item}); err != nil {
		w.Fatal(err)
	}
}

// mail is a message to me from this person, and to the others.
func mail(from string, threading contract.Threading, others ...string) contract.Envelope {
	e := contract.Envelope{
		Direction: contract.DirectionIn, SortAt: start, Threading: threading, DeliveredTo: []string{me},
		Participants: []contract.Participant{person(contract.RoleFrom, from), person(contract.RoleTo, me)},
	}
	for _, other := range others {
		e.Participants = append(e.Participants, person(contract.RoleTo, other))
	}
	return e
}

func person(role contract.Role, address string) contract.Participant {
	return contract.Participant{Role: role, Address: contract.Address{Kind: "madeup", Value: address}}
}

// place is where a message went. The thread that a message starts is called after it: t1 for the first message.
type place struct{ thread, other string }

// store does what intake does with a message, less all that has nothing to do with its thread.
func (w *world) store(kind string, e contract.Envelope) place {
	w.Helper()
	w.count++
	id, n := "m"+strconv.Itoa(w.count), strconv.Itoa(w.count)
	var got place
	err := commit.New(w.client, "main", "a1", commit.Nobody).Do(w.Context(), func(ctx context.Context, tx *commit.Tx) error {
		finder := New(w.client, "main", "a1", tx, Message{ID: id, Type: kind, Envelope: e})
		found, err := finder.Find(ctx)
		if err != nil {
			return err
		}
		got = place{found.Thread, found.Other}
		if found.InSpam != "" && got.thread != "" {
			w.Error("it gives a thread in spam as well as another")
		}
		w.inSpam = found.InSpam
		if got.thread == "" {
			got.thread = "t" + n
			tx.PutUnread(rows.ThreadKey("a1", got.thread))
		}
		if err := finder.Point(ctx, got.thread); err != nil {
			return err
		}
		tx.PutUnread(messageRow(id, e))
		tx.Log(rows.Item{})
		return nil
	})
	if err != nil {
		w.Fatal(err)
	}
	return got
}

// messageRow has what a finder reads, as intake writes it.
func messageRow(id string, e contract.Envelope) rows.Item {
	item := rows.MessageKey("a1", id)
	var participants, delivered []types.AttributeValue
	for _, p := range e.Participants {
		participants = append(participants, &types.AttributeValueMemberM{Value: rows.Item{
			"address": &types.AttributeValueMemberM{Value: rows.Item{"kind": rows.Text(p.Address.Kind), "value": rows.Text(p.Address.Value)}},
		}})
	}
	for _, address := range e.DeliveredTo {
		delivered = append(delivered, rows.Text(address))
	}
	item["participants"] = &types.AttributeValueMemberL{Value: participants}
	item["deliveredTo"] = &types.AttributeValueMemberL{Value: delivered}
	return item
}

func (w *world) check(what string, got, want place) {
	w.Helper()
	if got != want {
		w.Errorf("%s went in %+v, not %+v", what, got, want)
	}
}

func own(key string, joins ...string) contract.Threading {
	return contract.Threading{Own: key, Joins: joins}
}

func TestTheFirstKeyThatLeadsToAThreadWins(t *testing.T) {
	w := newWorld(t)
	w.check("the first", w.store("madeup", mail(ana, own("a"))), place{"t1", ""})
	w.check("one of its own", w.store("madeup", mail(ben, own("b"))), place{"t2", ""})
	w.check("a reply", w.store("madeup", mail(carl, own("c", "none", "a", "a"))), place{"t1", ""})
	w.check("a reply to both", w.store("madeup", mail(carl, own("d", "b", "c", "a"))), place{"t2", "t1"})
	w.check("a reply to the reply", w.store("madeup", mail(ben, own("e", "d"))), place{"t2", ""})
	w.check("no key", w.store("madeup", mail(ana, own(""))), place{"t6", ""})
	w.check("the same key again", w.store("madeup", mail(ana, own("a"))), place{"t1", ""})
	w.check("only its own key", w.store("madeup", mail(ana, own("f", "f"))), place{"t8", ""})
}

// A message that names only the one before it may find that both are there, in two threads.
func TestAMessageThatLinksTwoThreads(t *testing.T) {
	w := newWorld(t)
	w.check("the third", w.store("madeup", mail(ana, own("c", "b"))), place{"t1", ""})
	w.check("the first", w.store("madeup", mail(ana, own("a"))), place{"t2", ""})
	w.check("the second", w.store("madeup", mail(ana, own("b", "a"))), place{"t1", "t2"})
	w.check("a fourth", w.store("madeup", mail(ana, own("d", "a"))), place{"t2", ""})
}

func TestAReservedKeyNeedsASharedParticipant(t *testing.T) {
	for name, tc := range map[string]struct {
		reply, original contract.Envelope
		joins           bool
	}{
		"the writer got the reply":      {mail(ana, own("b", "a"), ben), mail(ben, own("a")), true},
		"both went to somebody else":    {mail(ana, own("b", "a"), carl), mail(ben, own("a"), carl), true},
		"only the account is in both":   {mail(ana, own("b", "a")), mail(ben, own("a")), false},
		"only the account's other ones": {mail(ana, own("b", "a"), "also@madeup.example", "x@mine.example"), mail(ben, own("a"), "also@madeup.example", "x@mine.example"), false},
		"another kind of address": {mail(ana, own("b", "a")), func() contract.Envelope {
			e := mail(ben, own("a"))
			e.Participants[0].Address = contract.Address{Kind: "other", Value: ana}
			return e
		}(), false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.own("also@madeup.example")
			w.own("*@mine.example")
			w.check("the reply", w.store("madeup", tc.reply), place{"t1", ""})
			want := place{"t2", ""}
			if tc.joins {
				want.thread = "t1"
			}
			w.check("the original", w.store("madeup", tc.original), want)
			// The key is the original's now, so it needs no more checks.
			w.check("somebody else's reply", w.store("madeup", mail(carl, own("c", "a"))), want)
		})
	}
}

// An address that a message was delivered to is the account's, even if it holds that no longer.
func TestADeliveredAddressIsTheAccounts(t *testing.T) {
	w := newWorld(t)
	reply, original := mail(ana, own("b", "a"), "old@madeup.example"), mail(ben, own("a"), "old@madeup.example")
	reply.DeliveredTo = append(reply.DeliveredTo, "old@madeup.example")
	w.store("madeup", reply)
	w.check("the original", w.store("madeup", original), place{"t2", ""})
}

// Two people answer something that core never saw, each to the account alone.
func TestTwoRepliesToSomethingUnseen(t *testing.T) {
	w := newWorld(t)
	w.check("the first", w.store("madeup", mail(ana, own("b", "a"))), place{"t1", ""})
	w.check("the second", w.store("madeup", mail(ben, own("c", "a"))), place{"t2", ""})
	w.check("one more from the first", w.store("madeup", mail(ana, own("d", "a"))), place{"t1", ""})
	w.check("one to everybody", w.store("madeup", mail(carl, own("e", "a"), ana, ben)), place{"t1", ""})
}

func TestSuspectMessages(t *testing.T) {
	suspect := func(e contract.Envelope) contract.Envelope {
		e.Variables = map[string]any{contract.VariableSuspect: true}
		e.Threading.Weak = &contract.Weak{Key: "s", Search: true, WithinDays: 30}
		return e
	}
	w := newWorld(t)
	w.check("a suspect one", w.store("madeup", suspect(mail(ana, own("a", "b")))), place{"t1", ""})
	w.check("a real one with its key", w.store("madeup", mail(ana, own("a"))), place{"t2", ""})
	w.check("a real one with a key that it named", w.store("madeup", mail(ana, own("b"))), place{"t3", ""})
	w.check("a real one with its weak key", w.store("madeup", weak(ana, 0)), place{"t4", ""})
	w.check("a suspect reply", w.store("madeup", suspect(mail(ana, own("c", "a")))), place{"t5", ""})
	w.check("a reply to that", w.store("madeup", mail(ana, own("d", "c"))), place{"t6", ""})
}

func TestAMessageFromTheAccount(t *testing.T) {
	out := func(e contract.Envelope) contract.Envelope {
		e.Direction = contract.DirectionOut
		return e
	}
	w := newWorld(t)
	w.store("madeup", mail(ana, own("a")))
	w.check("one of the account's", w.store("madeup", out(mail(me, own("b", "a"), ana, ben))), place{"t2", ""})
	w.check("a reply to it", w.store("madeup", mail(ana, own("c", "b", "a"))), place{"t2", "t1"})
	w.check("a reply from somebody else", w.store("madeup", mail(ben, own("d", "b"))), place{"t2", ""})
}

func TestTypesDoNotShareKeys(t *testing.T) {
	w := newWorld(t)
	w.store("madeup", mail(ana, own("a")))
	w.check("another type's", w.store("other", mail(ana, own("b", "a"))), place{"t2", ""})
}

// weak is a message that searches by a weak key, some days after the start.
func weak(from string, days int) contract.Envelope {
	e := mail(from, contract.Threading{Weak: &contract.Weak{Key: "s", Search: true, WithinDays: 30, SharedParticipant: true}})
	e.SortAt = start.AddDate(0, 0, days)
	return e
}

func TestWeakKeys(t *testing.T) {
	quiet := func(from string, days int) contract.Envelope {
		e := weak(from, days)
		e.Threading.Weak.Search = false
		return e
	}
	w := newWorld(t)
	w.check("the first", w.store("madeup", quiet(ana, 0)), place{"t1", ""})
	w.check("one that doesn't search", w.store("madeup", quiet(ben, 1)), place{"t2", ""})
	w.check("one that shares only the older's writer", w.store("madeup", weak(ana, 2)), place{"t1", ""})
	w.check("one that shares nobody", w.store("madeup", weak(carl, 2)), place{"t4", ""})
	w.check("one that is just in time, by the last message", w.store("madeup", weak(ana, 32)), place{"t1", ""})
	w.check("one that is too late", w.store("madeup", weak(ana, 63)), place{"t6", ""})
	w.check("one that is too early", w.store("madeup", weak(ben, -30)), place{"t7", ""})
	anybody := weak("dora@madeup.example", 32)
	anybody.Threading.Weak.SharedParticipant = false
	w.check("one that needs to share nobody", w.store("madeup", anybody), place{"t1", ""})
	// A strong key with the same text is another key, and a strong one counts before a weak one.
	w.check("a strong key", w.store("madeup", mail(ana, own("x", "s"))), place{"t9", ""})
	both := weak(ana, 32)
	both.Threading.Joins = []string{"x"}
	w.check("both", w.store("madeup", both), place{"t9", ""})
}

func TestAWeakKeyHoldsTheNewestThreads(t *testing.T) {
	w := newWorld(t)
	name := func(n int) string { return fmt.Sprintf("p%d@madeup.example", n) }
	for n := range 12 { // the oldest comes last, so that it isn't kept at all
		w.store("madeup", weak(name(n), 11-n))
	}
	w.check("one for the oldest that it holds", w.store("madeup", weak(name(9), 2)), place{"t10", ""})
	w.check("one for an older", w.store("madeup", weak(name(10), 1)), place{"t14", ""})
	// An old message that comes late doesn't make a thread look older.
	w.check("one that comes late", w.store("madeup", weak(name(0), -10)), place{"t1", ""})
	w.check("one 30 days after the newest", w.store("madeup", weak(name(0), 41)), place{"t1", ""})
}

func TestAThreadThatIsGone(t *testing.T) {
	for name, gone := range map[string]func(*world){
		"in spam": func(w *world) {
			w.put(lists.Move(rows.Item{
				rows.PK: rows.ThreadKey("a1", "t1")[rows.PK], rows.SK: rows.Text("META"), rows.Rev: rows.Text("r"),
			}, labels.Spam, lists.ByYou, 1))
		},
		"being purged": func(w *world) {
			item := rows.ThreadKey("a1", "t1")
			item[rows.Rev], item[purging] = rows.Text("r"), rows.Number(1)
			w.put(item)
		},
		"purged": func(w *world) {
			key := rows.ThreadKey("a1", "t1")
			err := commit.New(w.client, "main", "a1", commit.Nobody).Do(w.Context(), func(ctx context.Context, tx *commit.Tx) error {
				tx.DeleteUnread(text(key[rows.PK]), text(key[rows.SK]))
				tx.Log(rows.Item{})
				return nil
			})
			if err != nil {
				w.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			first := weak(ana, 0)
			first.Threading.Own, first.Threading.Joins = "a", []string{"z"}
			w.store("madeup", first)
			gone(w)
			reply := weak(ana, 0)
			reply.Threading.Own, reply.Threading.Joins = "b", []string{"a", "z"}
			w.check("a reply", w.store("madeup", reply), place{"t2", ""})
			if want := name == "in spam"; (w.inSpam == "t1") != want || !want && w.inSpam != "" {
				t.Errorf("the thread in spam is %q", w.inSpam)
			}
			// Its keys lead to the new thread now.
			w.check("another to the first", w.store("madeup", mail(ana, own("c", "a"))), place{"t2", ""})
			w.check("another to the one before", w.store("madeup", mail(ana, own("z"))), place{"t2", ""})
		})
	}
}

// The checks on what a stranger's keys lead to hold for a thread in spam too.
func TestWhichThreadInSpam(t *testing.T) {
	spam := func(w *world, thread string) {
		w.put(lists.Move(rows.Item{
			rows.PK: rows.ThreadKey("a1", thread)[rows.PK], rows.SK: rows.Text("META"), rows.Rev: rows.Text("r"),
		}, labels.Spam, lists.ByYou, 1))
	}
	for name, c := range map[string]struct {
		first, next contract.Envelope
		want        string
	}{
		"a key":                         {mail(ana, own("a")), mail(ben, own("b", "a")), "t1"},
		"a reserved key, and a shared":  {mail(ana, own("b", "a"), ben), mail(ben, own("a")), "t1"},
		"a reserved key, and no shared": {mail(ana, own("b", "a")), mail(ben, own("a")), ""},
		"a weak key":                    {weak(ana, 0), weak(ana, 1), "t1"},
		"a weak key, too late":          {weak(ana, 0), weak(ana, 31), ""},
		"none":                          {mail(ana, own("a")), mail(ana, own("b")), ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.store("madeup", c.first)
			spam(w, "t1")
			w.check("the next", w.store("madeup", c.next), place{"t2", ""})
			if w.inSpam != c.want {
				t.Errorf("the thread in spam is %q, not %q", w.inSpam, c.want)
			}
		})
	}
	w := newWorld(t)
	w.store("madeup", mail(ana, own("a")))
	w.store("madeup", mail(ana, own("b")))
	w.store("madeup", mail(ana, own("c")))
	spam(w, "t1")
	spam(w, "t2")
	w.store("madeup", mail(ana, own("d", "b", "a")))
	if w.inSpam != "t2" {
		t.Errorf("of two in spam it is %q, not the first", w.inSpam)
	}
	w.check("one that leads to one in neither", w.store("madeup", mail(ana, own("e", "a", "c"))), place{"t4", "t3"})
}

func TestErrorsHoldNoKeyOrAddress(t *testing.T) {
	// The answer to every read is a reserved key, and the message that reserved it, in one.
	const row = `{"Item":{"rev":{"S":"r"},"thread":{"S":"t1"},"message":{"S":"m1"},"reserved":{"BOOL":true},"participants":` +
		`{"L":[{"M":{"address":{"M":{"kind":{"S":"madeup"},"value":{"S":"ana@madeup.example"}}}}}]}}}`
	for _, operation := range []string{"GetItem", "Query"} {
		t.Run(operation, func(t *testing.T) {
			client := dynamodb.NewFromConfig(dynamotest.New(t, func(r dynamotest.Request) (int, string) {
				if r.Operation == operation {
					return dynamotest.Denied()
				}
				return http.StatusOK, row
			}).Config())
			err := commit.New(client, "main", "a1", commit.Nobody).Do(t.Context(), func(ctx context.Context, tx *commit.Tx) error {
				_, err := New(client, "main", "a1", tx, Message{ID: "m2", Type: "madeup", Envelope: mail(ana, own("secret"))}).Find(ctx)
				return err
			})
			if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "@") {
				t.Errorf("the error is %v", err)
			}
		})
	}
}
