package byaddress

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

var start = time.Date(2026, 12, 30, 0, 15, 0, 123e6, time.UTC)

func address(name string) contract.Address {
	return contract.Address{Kind: "madeup", Value: name + "@madeup.example"}
}

func is(role contract.Role, name string) contract.Participant {
	return contract.Participant{Role: role, Address: address(name)}
}

// with is an envelope whose time is so many minutes after the start.
func with(minute int, participants ...contract.Participant) contract.Envelope {
	return contract.Envelope{SortAt: start.Add(time.Duration(minute) * time.Minute), Participants: participants}
}

// nameOf is a name for the stored envelope, which goes by what is in it, as intake's does.
func nameOf(e contract.Envelope) string {
	hash := sha256.Sum256(fmt.Append(nil, e))
	return ".envelope-" + hex.EncodeToString(hash[:])
}

type world struct {
	*testing.T
	client *dynamodb.Client
}

func newWorld(t *testing.T) world {
	t.Helper()
	return world{t, dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())}
}

// add writes the rows of a message, and the message too if it is stored.
func (w world) add(message string, stored bool, e contract.Envelope) {
	w.Helper()
	name := nameOf(e)
	if err := Add(w.Context(), w.client, "main", "a1", message, name, e, 3); err != nil {
		w.Fatal(err)
	}
	if !stored {
		return
	}
	row := rows.MessageKey("a1", message)
	row["thread"], row["envelope"] = rows.Text("thread-of-"+message), rows.Text(name)
	if err := rows.PutAll(w.Context(), w.client, "main", []rows.Item{row}); err != nil {
		w.Fatal(err)
	}
}

// all reads every page, and gives the IDs of the messages and how many pages there were.
func (w world) all(of contract.Address, onlyFrom bool) (ids []string, pages int) {
	w.Helper()
	before := ""
	for {
		page, err := Read(w.Context(), w.client, "main", "a1", of, onlyFrom, before)
		if err != nil {
			w.Fatal(err)
		}
		pages++
		if len(page.Messages) > pageSize || page.More != (page.Next != "") || page.More == page.NextAt.IsZero() {
			w.Fatalf("a page has %d messages, and more is %t with the cursor %q", len(page.Messages), page.More, page.Next)
		}
		for _, m := range page.Messages {
			ids = append(ids, m.ID)
		}
		if !page.More {
			return ids, pages
		}
		before = page.Next
	}
}

func TestAnAddressHasOneRowForAMessage(t *testing.T) {
	w := newWorld(t)
	w.add("m1", true, with(0, is(contract.RoleTo, "sam"), is(contract.RoleFrom, "sam"), is(contract.RoleTo, "sam"), is(contract.RoleCc, "kim")))
	page, err := Read(t.Context(), w.client, "main", "a1", address("sam"), false, "")
	if err != nil {
		t.Fatal(err)
	}
	want := Message{ID: "m1", Thread: "thread-of-m1", At: start, Roles: []contract.Role{contract.RoleTo, contract.RoleFrom}, Vectors: 3}
	for i := range page.Messages {
		page.Messages[i].envelope = ""
	}
	if len(page.Messages) != 1 || fmt.Sprint(page.Messages[0]) != fmt.Sprint(want) {
		t.Errorf("the page is %+v, not %+v", page, want)
	}
	for name, want := range map[string]int{"sam": 1, "kim": 0} {
		if ids, _ := w.all(address(name), true); len(ids) != want {
			t.Errorf("%d messages are from %s, not %d", len(ids), name, want)
		}
	}
	if ids, _ := w.all(contract.Address{Kind: "other", Value: address("sam").Value}, false); len(ids) != 0 {
		t.Error("an address of another kind has the message")
	}
}

func TestAnAddressWithNoMessages(t *testing.T) {
	if ids, pages := newWorld(t).all(address("sam"), false); len(ids) != 0 || pages != 1 {
		t.Errorf("there are %d messages on %d pages", len(ids), pages)
	}
}

// A page isn't the last because some of its messages were never stored, and none comes twice.
func TestPages(t *testing.T) {
	w := newWorld(t)
	var all, from []string
	for n := 129; n >= 0; n-- { // the newest first, as they are read
		id, stored, role := fmt.Sprintf("m%03d", n), n%3 != 0, contract.RoleTo
		if n%2 == 0 {
			role = contract.RoleFrom
		}
		w.add(id, stored, with(n, is(role, "sam")))
		if stored {
			if all = append(all, id); role == contract.RoleFrom {
				from = append(from, id)
			}
		}
	}
	if ids, pages := w.all(address("sam"), false); !slices.Equal(ids, all) || pages != 3 {
		t.Errorf("on %d pages there are %v", pages, ids)
	}
	if ids, pages := w.all(address("sam"), true); !slices.Equal(ids, from) || pages != 2 {
		t.Errorf("on %d pages those from it are %v", pages, ids)
	}
}

func TestAPageThatIsJustFull(t *testing.T) {
	w := newWorld(t)
	for n := range pageSize {
		w.add(fmt.Sprintf("m%03d", n), true, with(n, is(contract.RoleFrom, "sam")))
	}
	for _, onlyFrom := range []bool{false, true} {
		if ids, pages := w.all(address("sam"), onlyFrom); len(ids) != pageSize || pages != 1 {
			t.Errorf("there are %d messages on %d pages", len(ids), pages)
		}
	}
}

// Of two first deliveries at once, each writes its rows, and only one of them stores the message. The other's rows count for
// nothing, whichever came last, and whatever is in them.
func TestAMessageIsAsItsStoredEnvelopeSays(t *testing.T) {
	stored := with(1, is(contract.RoleFrom, "sam"), is(contract.RoleTo, "kim"))
	for name, lost := range map[string]contract.Envelope{
		"another time":    with(0, is(contract.RoleFrom, "sam"), is(contract.RoleTo, "kim")),
		"other roles":     with(1, is(contract.RoleTo, "sam"), is(contract.RoleFrom, "kim")),
		"other addresses": with(1, is(contract.RoleFrom, "pat"), is(contract.RoleTo, "kim")),
	} {
		for _, lostIsLast := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, last is %t", name, lostIsLast), func(t *testing.T) {
				w := newWorld(t)
				if !lostIsLast {
					w.add("m1", false, lost)
				}
				w.add("m1", true, stored)
				if lostIsLast {
					w.add("m1", false, lost)
				}
				for _, c := range []struct {
					name     string
					onlyFrom bool
					want     []string
				}{
					{"sam", false, []string{"m1"}}, {"sam", true, []string{"m1"}},
					{"kim", false, []string{"m1"}}, {"kim", true, nil}, {"pat", false, nil},
				} {
					if ids, _ := w.all(address(c.name), c.onlyFrom); !slices.Equal(ids, c.want) {
						t.Errorf("%s has %v, not %v", c.name, ids, c.want)
					}
				}
			})
		}
	}
}

// A page can end between the rows of two envelopes of one message. The next page has the message then.
func TestAPageThatEndsInsideAMessage(t *testing.T) {
	for _, swapped := range []bool{false, true} { // so that the stored one comes first once, and last once
		w := newWorld(t)
		one, other := with(0, is(contract.RoleTo, "sam")), with(0, is(contract.RoleTo, "sam"), is(contract.RoleTo, "kim"))
		if swapped {
			one, other = other, one
		}
		w.add("m000", true, one)
		w.add("m000", false, other)
		want := []string{"m000"}
		for n := 1; n < pageSize; n++ {
			id := fmt.Sprintf("m%03d", n)
			w.add(id, true, with(n, is(contract.RoleTo, "sam")))
			want = append([]string{id}, want...)
		}
		if ids, pages := w.all(address("sam"), false); !slices.Equal(ids, want) || pages != 2 {
			t.Errorf("on %d pages there are %v", pages, ids)
		}
	}
}

// DynamoDB gives at most 1 MB at a time, so one query may find nothing from an address. Reading ends all the same, and goes on
// from there.
func TestManyMessagesToAnAddressAndOneFromIt(t *testing.T) {
	const perReply = 2
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	server := dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if r.Operation == "Query" {
			r.Body["Limit"] = float64(perReply)
		}
		return table.Answer(r)
	})
	w := world{t, dynamodb.NewFromConfig(server.Config())}
	w.add("oldest", true, with(0, is(contract.RoleFrom, "sam")))
	for n := range 2*perReply*maxQueries + 1 {
		w.add(fmt.Sprintf("m%03d", n), true, with(n+1, is(contract.RoleTo, "sam")))
	}
	if ids, pages := w.all(address("sam"), true); !slices.Equal(ids, []string{"oldest"}) || pages != 3 {
		t.Errorf("on %d pages there are %v", pages, ids)
	}
}

// The counts of made-up messages, each with three vectors.
func TestCounts(t *testing.T) {
	w := newWorld(t)
	for n := range 10 {
		role := contract.RoleFrom
		if n == 5 {
			role = contract.RoleTo
		}
		w.add(fmt.Sprintf("m%d", n), n != 3, with(n, is(role, "sam"))) // one that was never stored counts too
	}
	minute := func(n int) time.Time { return start.Add(time.Duration(n) * time.Minute) }
	whole := func(n int) time.Time { return minute(n).Truncate(time.Second) }
	for name, c := range map[string]struct {
		since, before time.Time
		enough        int64
		want          []int // the minutes
		back          time.Time
	}{
		"all":               {enough: 100, want: []int{9, 8, 7, 6, 4, 3, 2, 1, 0}},
		"just all":          {enough: 26, want: []int{9, 8, 7, 6, 4, 3, 2, 1, 0}},
		"since":             {since: minute(7), enough: 100, want: []int{9, 8, 7}},
		"before":            {before: minute(2), enough: 100, want: []int{1, 0}},
		"more than enough":  {enough: 5, want: []int{9, 8}, back: whole(8)},
		"exactly enough":    {enough: 6, want: []int{9, 8, 7}, back: whole(7)},
		"within some":       {since: minute(1), before: minute(8), enough: 2, want: []int{7}, back: whole(7)},
		"nothing in a time": {since: minute(20), enough: 2},
	} {
		got, back, err := Counts(t.Context(), w.client, "main", "a1", address("sam"), c.since, c.before, c.enough)
		var want []Count
		for _, n := range c.want {
			want = append(want, Count{minute(n), 3})
		}
		if err != nil || !slices.Equal(got, want) || !back.Equal(c.back) {
			t.Errorf("%s: it counts %v back to %s, with the error %v", name, got, back, err)
		}
	}
}

// With the limit reached inside a second, the rest of that second counts too.
func TestCountsHaveWholeSeconds(t *testing.T) {
	w := newWorld(t)
	for n := range 4 {
		e := with(0, is(contract.RoleFrom, "sam"))
		e.SortAt = e.SortAt.Add(time.Duration(n/3)*time.Minute + time.Duration(n)*time.Millisecond)
		w.add(fmt.Sprintf("m%d", n), true, e)
	}
	got, back, err := Counts(t.Context(), w.client, "main", "a1", address("sam"), time.Time{}, time.Time{}, 4)
	if err != nil || len(got) != 4 || !back.IsZero() {
		t.Errorf("it counts %v back to %s, with the error %v", got, back, err)
	}
}

// Reading stops with very many messages to an address, and says how far it came.
func TestCountsOfManyMessagesToAnAddress(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	server := dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if r.Operation == "Query" {
			r.Body["Limit"] = 1.0
		}
		return table.Answer(r)
	})
	w := world{t, dynamodb.NewFromConfig(server.Config())}
	for n := range maxQueries + 1 {
		w.add(fmt.Sprintf("m%02d", n), true, with(n, is(contract.RoleTo, "sam")))
	}
	got, back, err := Counts(t.Context(), w.client, "main", "a1", address("sam"), time.Time{}, time.Time{}, 4)
	if want := start.Add(time.Minute).Truncate(time.Second).Add(time.Second); err != nil || len(got) != 0 || !back.Equal(want) {
		t.Errorf("it counts %v back to %s, with the error %v", got, back, err)
	}
}

func TestReadingBeforeATime(t *testing.T) {
	w := newWorld(t)
	for n := range 3 {
		w.add(fmt.Sprintf("m%d", n), true, with(n, is(contract.RoleFrom, "sam")))
	}
	page, err := Read(t.Context(), w.client, "main", "a1", address("sam"), true, Before(start.Add(time.Minute)))
	if err != nil || len(page.Messages) != 1 || page.Messages[0].ID != "m0" || !page.NextAt.IsZero() {
		t.Errorf("the page is %+v, with the error %v", page, err)
	}
}

// A kind and an address as long as the contract allows, in letters of 4 bytes.
func TestTheLongestAddresses(t *testing.T) {
	w := newWorld(t)
	long := contract.Address{Kind: strings.Repeat("k", 32), Value: strings.Repeat("😀", 999)}
	one, other := long, long
	one.Value, other.Value = long.Value+"a", long.Value+"b"
	w.add("m1", true, with(0, contract.Participant{Role: contract.RoleFrom, Address: one}))
	w.add("m2", true, with(1, contract.Participant{Role: contract.RoleFrom, Address: other}))
	for id, of := range map[string]contract.Address{"m1": one, "m2": other} {
		if ids, _ := w.all(of, false); !slices.Equal(ids, []string{id}) {
			t.Errorf("one of two long addresses has %v, not %s", ids, id)
		}
	}
	key := rows.AddressPartition("a1", one.Kind, one.Value)
	if made := rows.AddressPartition("a1", one.Kind, key[strings.LastIndex(key, "#")+1:]); made == key {
		t.Error("an address that is the hash of a long one has its key")
	}
}

func TestErrorsHaveNoAddress(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) {
		return http.StatusBadRequest, `{"__type":"com.amazonaws.dynamodb.v20120810#ValidationException","message":"bad key sam@madeup.example"}`
	})
	client := dynamodb.NewFromConfig(server.Config())
	_, reading := Read(t.Context(), client, "main", "a1", address("sam"), false, "")
	_, _, counting := Counts(t.Context(), client, "main", "a1", address("sam"), time.Time{}, time.Time{}, 1)
	for _, err := range []error{reading, counting, Add(t.Context(), client, "main", "a1", "m1", ".envelope-aa", with(0, is(contract.RoleFrom, "sam")), 1)} {
		if err == nil || strings.Contains(err.Error(), "sam") || !strings.Contains(err.Error(), "ValidationException") {
			t.Errorf("the error is %v", err)
		}
	}
}
