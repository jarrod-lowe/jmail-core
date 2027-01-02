package intake

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func someone(role contract.Role, name string) contract.Participant {
	return contract.Participant{Role: role, Name: name, Address: contract.Address{Kind: "madeup", Value: name + "@madeup.example"}}
}

// about is what the nth message of a conversation is about.
func about(n int) *contract.About {
	return &contract.About{Key: "thing", Name: "A thing", State: contract.StateBad, Says: "Try " + strconv.Itoa(n) + " failed", Link: "https://madeup.example/" + strconv.Itoa(n)}
}

// said is the nth message of a conversation, from this person to me and everybody else. It names all those before it.
func said(t *testing.T, n int, from string) *message {
	t.Helper()
	m := newMessage(t)
	e := &m.envelope
	e.DedupeKey, e.Title, e.Preview = "key"+strconv.Itoa(n), "Title "+strconv.Itoa(n), "Preview "+strconv.Itoa(n)
	e.SortAt = time.Date(2026, 12, 31, 23, 58+n, 0, 0, time.UTC) // so the third is in the next month
	e.Participants = []contract.Participant{someone(contract.RoleFrom, from), someone(contract.RoleTo, "me"), someone(contract.RoleTo, "list")}
	e.SenderKind, e.About = contract.SenderNotification, about(n)
	e.Threading = contract.Threading{Own: "k" + strconv.Itoa(n)}
	for before := n - 1; before >= 0; before-- {
		e.Threading.Joins = append(e.Threading.Joins, "k"+strconv.Itoa(before))
	}
	return m
}

// thread gives the row of a thread, less what is by chance, and which message came last.
func (w *world) thread(id string) rows.Item {
	w.Helper()
	for _, item := range w.rows("T#" + id) {
		if text(item[rows.SK]) != "META" {
			continue
		}
		if text(item["contentRev"]) != text(item[rows.Rev]) {
			w.Error("the thread's contentRev isn't that of the last message")
		}
		for _, name := range []string{rows.PK, rows.Rev, "contentRev", lastIn} {
			delete(item, name)
		}
		return item
	}
	w.Fatal("the thread isn't there")
	return nil
}

// orders are all the orders of the numbers up to n.
func orders(n int) [][]int {
	if n == 0 {
		return [][]int{nil}
	}
	var all [][]int
	for _, order := range orders(n - 1) {
		for at := range n {
			all = append(all, slices.Insert(slices.Clone(order), at, n-1))
		}
	}
	return all
}

// The done-when of the step: the messages make one thread, and the same one, whichever arrives first.
func TestAConversationIsOneThreadInAnyOrder(t *testing.T) {
	writers := []string{"ana", "ben", "ana", "carl"}
	for _, order := range orders(len(writers)) {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			w := newWorld(t)
			var got Committed
			numbers := map[string]int64{}
			for i, n := range order {
				m := said(t, n, writers[n])
				w.upload(m)
				next := w.commit(m)
				if i > 0 && next.ThreadID != got.ThreadID {
					t.Fatal("there are two threads")
				}
				got = next
				numbers[got.MessageID] = int64(i + 1)
			}
			at := func(n int) types.AttributeValue {
				return rows.Text(rows.Position(said(t, n, "").envelope.SortAt, MessageID("a1", "madeup", "key"+strconv.Itoa(n))))
			}
			who := func(name string, n int) types.AttributeValue {
				return mapValue(rows.Item{
					"kind": rows.Text("madeup"), "value": rows.Text(name + "@madeup.example"), "name": rows.Text(name), "last": at(n),
				})
			}
			same(t, "the thread", w.thread(got.ThreadID), rows.Item{
				rows.SK: rows.Text("META"), "subject": rows.Text("Title 0"), "preview": rows.Text("Preview 3"),
				"first": at(0), "last": at(3), "arrived": rows.Number(4), "lastAt": rows.Number(said(t, 3, "").envelope.SortAt.UnixMilli()),
				"people": listOf([]types.AttributeValue{who("carl", 3), who("ana", 2), who("ben", 1)}),
				"seen":   boolean(false), "unseenNumbers": listOf([]types.AttributeValue{rows.Number(1), rows.Number(4)}), "count": rows.Number(4), "types": mapValue(rows.Item{"madeup": rows.Number(4)}),
				"newestIn": mapValue(rows.Item{
					"last": at(3), "senderKind": rows.Text("notification"), "about": mapValue(rows.Item{
						"key": rows.Text("thing"), "name": rows.Text("A thing"), "state": rows.Text("bad"),
						"says": rows.Text("Try 3 failed"), "link": rows.Text("https://madeup.example/3"),
					}),
				}),
				"labels": mapValue(rows.Item{"inbox": mapValue(rows.Item{"by": rows.Text("core"), "at": rows.Number(now.UnixMilli())})}),
			})
			// Only these go by which came first.
			if last := order[len(order)-1]; text(w.rowOf(got.ThreadID)[lastIn]) != text(at(last)) {
				t.Error("the message that came last isn't the thread's lastIn")
			}
			for _, item := range slices.Concat(w.rows("M#"), w.rows("T#")) {
				for id, number := range numbers {
					if (strings.Contains(text(item[rows.PK]), id) || strings.HasSuffix(text(item[rows.SK]), id)) && w.number(item[arrived]).Int64() != number {
						t.Errorf("a message isn't number %d in one of its rows", number)
					}
				}
			}
			if members := len(w.rows("T#")) - 1; members != 4 {
				t.Errorf("the thread has %d messages", members)
			}
			w.checkLists(map[string]month{"inbox 2027-01": {1, 1}, "all 2027-01": {1, 1}, "unseen 2027-01": {1, 1}})
			for _, item := range w.rows("M#") {
				if text(item[threadID]) != got.ThreadID || item[alsoIn] != nil {
					t.Error("a message's row says another thread")
				}
			}
			for _, item := range w.rows("K#") {
				if item["reserved"] != nil {
					t.Error("a message's key is still reserved by another")
				}
			}
		})
	}
}

// Messages of one moment are in the order of their IDs, whichever arrives first.
func TestMessagesOfOneMoment(t *testing.T) {
	var want rows.Item
	for _, order := range orders(3) {
		w := newWorld(t)
		var got Committed
		for _, n := range order {
			m := said(t, n, "p"+strconv.Itoa(n))
			m.envelope.SortAt = now
			w.upload(m)
			got = w.commit(m)
		}
		row := w.thread(got.ThreadID)
		if want == nil {
			want = row
		}
		same(t, "the thread", row, want)
	}
}

func TestAMessageThatLinksTwoThreads(t *testing.T) {
	w := newWorld(t)
	got := map[int]Committed{}
	for _, n := range []int{2, 0, 1} {
		m := said(t, n, "ana")
		if n > 0 { // it names only the one before it
			m.envelope.Threading.Joins = m.envelope.Threading.Joins[:1]
		}
		w.upload(m)
		got[n] = w.commit(m)
	}
	if got[1].ThreadID != got[2].ThreadID || got[1].ThreadID == got[0].ThreadID {
		t.Errorf("the messages went in %v", got)
	}
	for _, item := range w.rows("M#") {
		want := ""
		if text(item[rows.PK]) == "A#a1#M#"+got[1].MessageID {
			want = got[0].ThreadID
		}
		if text(item[alsoIn]) != want {
			t.Errorf("a message's row names %q as another thread, not %q", text(item[alsoIn]), want)
		}
	}
	w.checkLists(map[string]month{
		"inbox 2026-12": {1, 1}, "all 2026-12": {1, 1}, "unseen 2026-12": {1, 1},
		"inbox 2027-01": {1, 1}, "all 2027-01": {1, 1}, "unseen 2027-01": {1, 1},
	})
}

func TestSuspectMailJoinsNothing(t *testing.T) {
	w := newWorld(t)
	var ids []string
	for n := range 3 {
		m := said(t, n, "ana")
		m.envelope.Variables[contract.VariableSuspect] = n == 1
		if n == 2 {
			m.envelope.Threading.Joins = m.envelope.Threading.Joins[:1] // the suspect one
		}
		w.upload(m)
		ids = append(ids, w.commit(m).ThreadID)
	}
	if ids[0] == ids[1] || ids[1] == ids[2] || ids[0] == ids[2] {
		t.Errorf("the threads are %v", ids)
	}
}

// The thread says what its newest message that came in does, by its time, whichever is stored first.
func TestAThreadSaysWhoItsNewestIsFrom(t *testing.T) {
	nothing := func(e *contract.Envelope) { e.SenderKind, e.About = "", nil }
	mine := func(e *contract.Envelope) { e.Direction = contract.DirectionOut }
	for name, c := range map[string]struct {
		change map[int]func(*contract.Envelope)
		kind   contract.SenderKind
		about  *contract.About
	}{
		"all say":                   {nil, contract.SenderNotification, about(2)},
		"the newest says nothing":   {map[int]func(*contract.Envelope){2: nothing}, contract.SenderUnknown, nil},
		"the newest is of a person": {map[int]func(*contract.Envelope){2: func(e *contract.Envelope) { e.SenderKind, e.About = contract.SenderPerson, nil }}, contract.SenderPerson, nil},
		"an older says nothing":     {map[int]func(*contract.Envelope){1: nothing}, contract.SenderNotification, about(2)},
		"the newest is mine":        {map[int]func(*contract.Envelope){2: mine}, contract.SenderNotification, about(1)},
		"the first is mine":         {map[int]func(*contract.Envelope){0: mine}, contract.SenderNotification, about(2)},
		"all are mine":              {map[int]func(*contract.Envelope){0: mine, 1: mine, 2: mine}, contract.SenderUnknown, nil},
	} {
		together := 0
		for _, order := range orders(3) {
			w := newWorld(t)
			var thread string // of the second message. One of mine is only in it if it was there first
			for _, n := range order {
				m := said(t, n, "ana")
				if change := c.change[n]; change != nil {
					change(&m.envelope)
				}
				if _, got := w.stores(m); n == 1 {
					thread = got.ThreadID
				}
			}
			row := w.rowOf(thread)
			if w.number(row["count"]).Int64() == 3 {
				together++
			}
			if kind, is := lists.Sender(row[lists.NewestIn]); kind != c.kind || !reflect.DeepEqual(is, c.about) {
				t.Errorf("%s, %v: it is of the kind %s, about %+v", name, order, kind, is)
			}
		}
		if together == 0 && name != "all are mine" || together < 6 && !strings.HasSuffix(name, "mine") {
			t.Errorf("%s: all three were in one thread only %d times", name, together)
		}
	}
}

// A thread that the account started has those it wrote to, until one of them answers. Only what comes in is unseen.
func TestAnAnswerToTheAccount(t *testing.T) {
	w := newWorld(t)
	asked := said(t, 0, "me")
	asked.envelope.Direction = contract.DirectionOut
	asked.envelope.Participants = []contract.Participant{
		someone(contract.RoleFrom, "me"), someone(contract.RoleTo, "ana"), someone(contract.RoleTo, "ben"),
	}
	w.upload(asked)
	first := w.commit(asked)
	people := func() (names []string) {
		for _, p := range list(w.thread(first.ThreadID)["people"]) {
			names = append(names, text(fields(p)["name"]))
		}
		return names
	}
	if got := people(); !slices.Equal(got, []string{"ana", "ben"}) {
		t.Errorf("the people are %v", got)
	}
	answer := said(t, 1, "ben")
	w.upload(answer)
	if w.commit(answer).ThreadID != first.ThreadID {
		t.Error("the answer is in another thread")
	}
	if got := people(); !slices.Equal(got, []string{"ben"}) {
		t.Errorf("the people are %v", got)
	}
	w.checkLists(map[string]month{"inbox 2026-12": {1, 1}, "all 2026-12": {1, 1}, "unseen 2026-12": {1, 1}})
}

func TestAThreadHasItsLast5Writers(t *testing.T) {
	for _, late := range []bool{false, true} {
		w := newWorld(t)
		order := []int{0, 1, 2, 3, 4, 5}
		if late {
			slices.Reverse(order)
		}
		var got Committed
		for _, n := range order {
			m := said(t, n, "p"+strconv.Itoa(n))
			w.upload(m)
			got = w.commit(m)
		}
		var names []string
		for _, p := range list(w.thread(got.ThreadID)["people"]) {
			names = append(names, text(fields(p)["name"]))
		}
		if strings.Join(names, " ") != "p5 p4 p3 p2 p1" {
			t.Errorf("the people are %v", names)
		}
	}
}

// If a type repeats a commit after its message joined a thread, nothing changes.
func TestTheSameReplyAgain(t *testing.T) {
	w := newWorld(t)
	for n := range 2 {
		m := said(t, n, "ana")
		w.upload(m)
		first := w.commit(m)
		if again := w.commit(m); again != first {
			t.Errorf("the answer is %+v, and was %+v", again, first)
		}
		m.envelope.DeliveryID = "d2"
		if again := w.commit(m); again != first {
			t.Errorf("the answer is %+v, and was %+v", again, first)
		}
		if count := w.number(w.rowOf(first.ThreadID)["count"]).Int64(); count != int64(n+1) {
			t.Errorf("the thread counts %d messages", count)
		}
	}
}

// rowOf gives the row of a thread as it is.
func (w *world) rowOf(id string) rows.Item {
	w.Helper()
	for _, item := range w.rows("T#" + id) {
		if text(item[rows.SK]) == "META" {
			return item
		}
	}
	w.Fatal("the thread isn't there")
	return nil
}

// Four conversations arrive all at once, in any order, while things go wrong. Each is still one thread.
func TestConversationsAllAtOnce(t *testing.T) {
	w := newWorld(t)
	table := dynamotest.NewTable(t, dynamotest.Faults{Conflict: 0.1, LostReply: 0.05})
	w.table = table
	w.aws = awstest.New(t, signedBy(t, "made-up", table), byUse(t, w.bucket))
	w.intake = intake(w.aws.Config())
	w.put(rows.SettingsItem("a1", rows.Settings{Language: "en"}))

	const conversations, each = 4, 5
	ids := make([][each]string, conversations)
	var group sync.WaitGroup
	for c := range conversations {
		for n := range each {
			m := said(t, n, "p"+strconv.Itoa(n))
			prefix := "c" + strconv.Itoa(c)
			m.envelope.DedupeKey = prefix + m.envelope.DedupeKey
			m.envelope.Threading.Own = prefix + m.envelope.Threading.Own
			for i := range m.envelope.Threading.Joins {
				m.envelope.Threading.Joins[i] = prefix + m.envelope.Threading.Joins[i]
			}
			w.upload(m)
			group.Go(func() {
				i := New(w.aws.Config(), adding(w.aws.Config()), "main", "files", "a1")
				var err error
				for range 50 { // as the type would, after losing to the others every time
					var got Committed
					if got, err = i.Commit(t.Context(), commit.Nobody, madeUpType, m.envelope); err == nil || errors.Is(err, ErrPrepareAgain) {
						ids[c][n] = got.ThreadID
						break
					}
				}
				if err != nil {
					t.Errorf("message %d of %d: %v", n, c, err)
				}
			})
		}
	}
	group.Wait()
	if t.Failed() {
		return
	}
	for c := range ids {
		for n := range each {
			if ids[c][n] != ids[c][0] {
				t.Errorf("conversation %d has more than one thread", c)
			}
		}
		if count := w.number(w.rowOf(ids[c][0])["count"]).Int64(); count != each {
			t.Errorf("conversation %d counts %d messages", c, count)
		}
	}
	w.checkLists(map[string]month{
		"inbox 2027-01": {conversations, conversations}, "all 2027-01": {conversations, conversations}, "unseen 2027-01": {conversations, conversations},
	})
}

// A commit must keep room for what later steps add to it, however many threads its keys lead to.
func TestAMessageWithEveryKeyIsASmallChange(t *testing.T) {
	w := newWorld(t)
	for n := range 10 {
		m := said(t, 0, "ana")
		m.envelope.DedupeKey, m.envelope.Threading.Own = "other"+strconv.Itoa(n), "o"+strconv.Itoa(n)
		w.upload(m)
		w.commit(m)
	}
	m := said(t, 1, "ben")
	m.envelope.Threading = contract.Threading{Own: "k", Weak: &contract.Weak{Key: "s", WithinDays: 30}}
	for n := range 10 {
		m.envelope.Threading.Joins = append(m.envelope.Threading.Joins, "o"+strconv.Itoa(n))
	}
	w.upload(m)
	w.commit(m)
	requests := w.table.Requests()
	items := requests[len(requests)-1].Body["TransactItems"].([]any)
	// The log, message, place in the thread and thread, 12 keys, PREP, the day's vectors, and for each of 3 lists 2 rows and
	// 2 months.
	if len(items) > 4+12+1+1+12 {
		data, _ := json.Marshal(items)
		t.Errorf("the change has %d items, of %d bytes", len(items), len(data))
	}
}
