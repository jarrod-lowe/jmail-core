package intake

import (
	"errors"
	"maps"
	"math/big"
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

// month is what one month of a list adds up to.
type month struct{ total, unread int64 }

// checkLists counts the rows of each list again, and fails unless they are what the rows of the months and the threads
// say, and what the test wants. The names in want are such as "inbox 2026-12".
func (w *world) checkLists(want map[string]month) {
	w.Helper()
	threads := map[string]rows.Item{}
	for _, item := range w.rows("T#") {
		if text(item[rows.SK]) == "META" {
			threads[strings.TrimPrefix(text(item[rows.PK]), "A#a1#T#")] = item
		}
	}
	counted, sums := map[string]month{}, map[string]uint64{}
	for _, item := range w.rows("L#") {
		at, id, _ := strings.Cut(text(item[rows.SK]), "#")
		thread := threads[id]
		if thread == nil || text(item[rows.Rev]) != text(thread[rows.Rev]) {
			w.Fatal("a row in a list isn't as its thread is")
		}
		ms := w.number(rows.Number(0))
		if ms.SetString(at, 10); ms.Cmp(w.number(thread["lastAt"])) != 0 {
			w.Error("a row in a list has another time than its thread")
		}
		name := strings.TrimPrefix(text(item[rows.PK]), "A#a1#L#") + " " + time.UnixMilli(ms.Int64()).UTC().Format("2006-01")
		m := counted[name]
		m.total++
		if thread["unread"].(*types.AttributeValueMemberBOOL).Value {
			m.unread++
		}
		counted[name] = m
		sums[name] += uint64(lists.Fingerprint(id, text(thread[rows.Rev])))
	}
	stored := map[string]month{}
	for _, item := range w.rows("MONTH#") {
		name := strings.TrimPrefix(text(item[rows.PK]), "A#a1#MONTH#") + " " + text(item[rows.SK])
		if m := (month{w.number(item["total"]).Int64(), w.number(item["unread"]).Int64()}); m != (month{}) {
			stored[name] = m // a month that every thread has left stays, with nothing in it
		}
		wrapped := new(big.Int).And(w.number(item["fingerprint"]), new(big.Int).SetUint64(1<<64-1))
		if wrapped.Uint64() != sums[name] {
			w.Errorf("the fingerprint of %s isn't the sum of its threads'", name)
		}
	}
	if !maps.Equal(counted, want) || !maps.Equal(stored, want) {
		w.Errorf("the lists have %v and the months say %v, not %v", counted, stored, want)
	}
}

func (w *world) number(value types.AttributeValue) *big.Int {
	w.Helper()
	n, _ := value.(*types.AttributeValueMemberN)
	if n == nil {
		w.Fatal("a number is missing")
	}
	i, ok := new(big.Int).SetString(n.Value, 10)
	if !ok {
		w.Fatalf("%s isn't a whole number", n.Value)
	}
	return i
}

// Threads stored before there were lists are in none, and another delivery must not take them off the totals.
func TestAThreadFromBeforeLists(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	w.upload(m)
	first := w.commit(m)
	for _, item := range w.rows("T#") {
		if text(item[rows.SK]) == "META" {
			delete(item, "labels")
			w.put(item)
		}
	}
	before := append(w.rows("L#"), w.rows("MONTH#")...)
	m.envelope.DeliveryID = "d2"
	if w.commit(m) != first {
		t.Error("there is another message or thread")
	}
	after := append(w.rows("L#"), w.rows("MONTH#")...)
	if len(before) != 6 || len(after) != 6 {
		t.Fatalf("there are %d rows of lists and months, and then %d", len(before), len(after))
	}
	was := map[string]rows.Item{}
	for _, item := range before {
		was[text(item[rows.PK])] = item
	}
	for _, item := range after {
		same(t, "a row of a list or month", item, was[text(item[rows.PK])])
	}
}

// New mail brings a thread back to the inbox. Another delivery of old mail doesn't.
func TestWhatBringsAThreadBack(t *testing.T) {
	w := newWorld(t)
	m := said(t, 0, "ana")
	w.upload(m)
	first := w.commit(m)
	moved := lists.Move(w.rowOf(first.ThreadID), "archive", lists.ByYou, 1)
	// As a commit would, less the lists, which other tests are about.
	w.put(moved)
	m.envelope.DeliveryID = "d2"
	w.commit(m)
	if place := lists.Place(w.rowOf(first.ThreadID)); place != "archive" {
		t.Errorf("after another delivery the thread is in %s", place)
	}
	reply := said(t, 1, "ben")
	w.upload(reply)
	if w.commit(reply).ThreadID != first.ThreadID {
		t.Error("the reply is in another thread")
	}
	same(t, "its place", fields(w.rowOf(first.ThreadID)["labels"]), rows.Item{"inbox": mapValue(rows.Item{
		"by": rows.Text("back-again"), "at": rows.Number(now.UnixMilli()), "from": rows.Text("archive"),
	})})
}

// Many messages at once, some delivered twice, in two months, while things go wrong. The totals are still right.
func TestTheTotalsAreRight(t *testing.T) {
	w := newWorld(t)
	table := dynamotest.NewTable(t, dynamotest.Faults{Conflict: 0.1, LostReply: 0.05})
	w.table = table
	w.aws = awstest.New(t, signedBy(t, "made-up", table), byUse(t, w.bucket))
	w.intake = intake(w.aws.Config())
	w.put(rows.SettingsItem("a1", rows.Settings{Language: "en"}))

	newYear := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	want := map[string]month{}
	var group sync.WaitGroup
	for n := range 24 {
		m := newMessage(t)
		m.envelope.DedupeKey, m.envelope.Threading.Own = "key"+strconv.Itoa(n), "k"+strconv.Itoa(n)
		in, year := "2026-12", n%2 == 1
		m.envelope.SortAt = newYear.Add(-time.Millisecond)
		if year {
			in, m.envelope.SortAt = "2027-01", newYear
		}
		unread := int64(1)
		if n%3 == 0 {
			m.envelope.Direction, unread = contract.DirectionOut, 0
		}
		for _, list := range []string{"inbox", "all", "unread"} {
			if list == "unread" && unread == 0 {
				continue
			}
			was := want[list+" "+in]
			want[list+" "+in] = month{was.total + 1, was.unread + unread}
		}
		w.upload(m)
		for delivery := range 2 {
			again := m.envelope
			again.DeliveryID = "d" + strconv.Itoa(delivery)
			group.Go(func() {
				i := New(w.aws.Config(), adding(w.aws.Config()), "main", "files", "a1")
				var err error
				for range 50 { // as the type would, after losing to the others every time
					if _, err = i.Commit(t.Context(), commit.Nobody, madeUpType, again); err == nil || errors.Is(err, ErrPrepareAgain) {
						break
					}
				}
				if err != nil {
					t.Errorf("message %d: %v", n, err)
				}
			})
		}
	}
	group.Wait()
	w.checkLists(want)
	w.checkVectors(map[string]int64{"2026-12-31": 12, "2027-01-01": 12})
}
