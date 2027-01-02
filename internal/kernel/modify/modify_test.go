package modify

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strconv"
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
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/unread"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// world is a made-up AWS with one account, and the client that a person's call has for it.
type world struct {
	*testing.T
	*threadstest.World
	account string
	client  *dynamodb.Client
	heard   *committest.Heard
	labels  []string // the IDs of the account's own
}

func newWorld(t *testing.T, account string, dynamo http.Handler) *world {
	w := &world{T: t, World: threadstest.NewOn(t, account, dynamo), account: account, heard: &committest.Heard{}}
	w.client = dynamodb.NewFromConfig(w.Config)
	return w
}

// everywhere runs a test on the stand-in for DynamoDB, and on DynamoDB Local if DYNAMODB_LOCAL has its address, such as
// http://localhost:8000.
func everywhere(t *testing.T, faults dynamotest.Faults, test func(*testing.T, *world)) {
	t.Run("stand-in", func(t *testing.T) { test(t, newWorld(t, "a1", dynamotest.NewTable(t, faults))) })
	t.Run("DynamoDB Local", func(t *testing.T) {
		address := os.Getenv("DYNAMODB_LOCAL")
		if address == "" {
			t.Skip("DYNAMODB_LOCAL is not set")
		}
		to, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		proxy := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(to)
			// It takes only letters and digits in the ID of a key, and doesn't check the signature.
			p.Out.Header.Set("Authorization", strings.Replace(p.In.Header.Get("Authorization"), "=made-up/", "=madeup/", 1))
		}}
		account := fmt.Sprintf("a%d", time.Now().UnixNano())
		makeTable(t, address)
		test(t, newWorld(t, account, proxy))
	})
}

// makeTable makes the table, which the tests share. Each has an account of its own.
func makeTable(t *testing.T, address string) {
	t.Helper()
	client := dynamodb.New(dynamodb.Options{
		Region: "ap-southeast-2", BaseEndpoint: &address,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "madeup", SecretAccessKey: "madeup"}, nil
		}),
	})
	_, err := client.CreateTable(t.Context(), &dynamodb.CreateTableInput{
		TableName: aws.String(threadstest.Table), BillingMode: types.BillingModePayPerRequest,
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String(rows.PK), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String(rows.SK), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String(rows.PK), KeyType: types.KeyTypeHash},
			{AttributeName: aws.String(rows.SK), KeyType: types.KeyTypeRange},
		},
	})
	if _, there := errors.AsType[*types.ResourceInUseException](err); err != nil && !there {
		t.Fatal(err)
	}
}

func (w *world) modifier() *Modifier {
	return New(w.client, threadstest.Table, w.account, "u1", w.heard)
}

func (w *world) do(key string, changes ...Change) []Result {
	w.Helper()
	results, err := w.modifier().Do(w.Context(), key, changes)
	if err != nil {
		w.Fatal(err)
	}
	if len(results) != len(changes) {
		w.Fatalf("there are %d results for %d changes", len(results), len(changes))
	}
	return results
}

// one makes one change, to a thread that is there. It isn't refused.
func (w *world) one(key string, c Change) lists.Thread {
	w.Helper()
	result := w.do(key, c)[0]
	if result.Thread == nil || result.Conflict {
		w.Fatal("the thread isn't there, or the change was refused")
	}
	return *result.Thread
}

// said stores a message of the conversation, from the account or to it, at this time.
func (w *world) said(conversation string, direction contract.Direction, at time.Time) intake.Committed {
	w.Helper()
	return w.Store(contract.Content{Display: contract.Display{Text: "Hello"}, Text: contract.Text{Body: "Hello", Full: "Hello"}},
		func(e *contract.Envelope, _ *[]intake.File) {
			e.Direction, e.SortAt = direction, at
			e.Threading = contract.Threading{Own: e.DedupeKey, Joins: []string{conversation}}
			e.Participants = []contract.Participant{
				{Role: contract.RoleFrom, Address: contract.Address{Kind: "madeup", Value: "one@madeup.example"}},
				{Role: contract.RoleTo, Address: contract.Address{Kind: "madeup", Value: "two@madeup.example"}},
			}
		})
}

// answered adds a message of the account's own to the conversation. Core can't put one in a thread that is there yet, so
// this makes one that came in into that.
func (w *world) answered(conversation, thread string, at time.Time) {
	w.Helper()
	before := w.row(rows.ThreadKey(w.account, thread))
	stored := w.said(conversation, in, at)
	if stored.ThreadID != thread {
		w.Fatal("the answer isn't in the thread")
	}
	w.Change(stored.MessageID, func(row rows.Item) {
		row["direction"] = rows.Text(string(out))
		delete(row, arrived)
	})
	w.put(rows.MessageInThread(w.account, thread, stored.MessageID, at))
	row := w.row(rows.ThreadKey(w.account, thread))
	row["lastIn"], row[arrived] = before["lastIn"], before[arrived]
	unread.Of(before).Save(row)
	w.put(row)
}

// row reads a row, which has to be there.
func (w *world) row(key rows.Item) rows.Item {
	w.Helper()
	reply, err := w.client.GetItem(w.Context(), &dynamodb.GetItemInput{
		TableName: aws.String(threadstest.Table), Key: key, ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		w.Fatal(err)
	}
	if reply.Item == nil {
		w.Fatal("a row isn't there")
	}
	return reply.Item
}

func (w *world) put(row rows.Item) {
	w.Helper()
	if _, err := w.client.PutItem(w.Context(), &dynamodb.PutItemInput{TableName: aws.String(threadstest.Table), Item: row}); err != nil {
		w.Fatal(err)
	}
}

func (w *world) isRead(message string) bool {
	w.Helper()
	row := w.row(rows.MessageKey(w.account, message))
	return !w.isUnread(w.row(rows.ThreadKey(w.account, text(row["thread"]))), message)
}

func (w *world) isUnread(thread rows.Item, message string) bool {
	w.Helper()
	row := w.row(rows.MessageKey(w.account, message))
	at, err := time.Parse(time.RFC3339Nano, text(row["sortAt"]))
	if err != nil {
		w.Fatal(err)
	}
	return unread.Is(thread, rows.Position(at, message), number(row[arrived]))
}

func is(value types.AttributeValue) bool {
	v, ok := value.(*types.AttributeValueMemberBOOL)
	return ok && v.Value
}

func (w *world) partition(name string) []rows.Item {
	w.Helper()
	reply, err := w.client.Query(w.Context(), &dynamodb.QueryInput{
		TableName: aws.String(threadstest.Table), ConsistentRead: aws.Bool(true),
		KeyConditionExpression: aws.String("PK = :pk"), ExpressionAttributeValues: rows.Item{":pk": rows.Text("A#" + w.account + "#" + name)},
	})
	if err != nil {
		w.Fatal(err)
	}
	return reply.Items
}

// changesOf are the log's rows of what the person did.
func (w *world) changesOf() []rows.Item {
	w.Helper()
	var found []rows.Item
	for _, row := range w.partition("LOG") {
		if text(row["who"]) == "user#u1" {
			found = append(found, row)
		}
	}
	return found
}

// check fails unless these threads agree with their messages, and each is in exactly one place, and the lists are what a
// count of the threads gives, and this many threads are unread.
func (w *world) check(want int, threads ...string) {
	w.Helper()
	unreads := 0
	in := map[string]map[string]rows.Item{} // the threads that should be in each list
	for _, l := range w.labels {
		in[l] = nil
	}
	for _, l := range labels.BuiltIn {
		in[l.ID] = nil
	}
	for _, id := range threads {
		thread := w.row(rows.ThreadKey(w.account, id))
		var places, others []string
		for label := range thread["labels"].(*types.AttributeValueMemberM).Value {
			if labels.IsPlace(label) {
				places = append(places, label)
			} else {
				others = append(others, label)
			}
		}
		if len(places) != 1 {
			w.Fatalf("a thread is in the places %q", places)
		}
		hidden := places[0] == "trash" || places[0] == "spam"
		if is(thread["unread"]) {
			unreads++
		}
		isIn := map[string]bool{places[0]: true, "all": !hidden, "unread": !hidden && is(thread["unread"])}
		for _, label := range others {
			isIn[label] = !hidden
		}
		for list, isIn := range isIn {
			if in[list] == nil {
				in[list] = map[string]rows.Item{}
			}
			if isIn {
				in[list][id] = thread
			}
		}
		var unreadOnes int64
		for _, message := range w.membersOf(id) {
			if w.isUnread(thread, message) {
				unreadOnes++
			}
		}
		for _, r := range unread.Of(thread) {
			unreadOnes -= r.To - r.From + 1
		}
		if unreadOnes != 0 || is(thread["unread"]) != (unread.Of(thread) != nil) {
			w.Error("a thread isn't as its messages are, or an unread number is no message's")
		}
	}
	if unreads != want {
		w.Errorf("%d threads are unread, not %d", unreads, want)
	}
	for list, threads := range in {
		w.checkList(list, threads)
	}
	w.checkTimers(threads)
}

// checkTimers fails unless there is a row for the timer of each of these threads that has one, and no other.
func (w *world) checkTimers(threads []string) {
	w.Helper()
	var want, got []string
	for _, id := range threads {
		if timer := lists.TimerOf(w.row(rows.ThreadKey(w.account, id))); timer != nil {
			want = append(want, text(rows.DueKey(w.account, timer.At, id)[rows.SK]))
		}
	}
	for _, row := range w.partition("DUE") {
		got = append(got, text(row[rows.SK]))
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		w.Errorf("the timers are %q, and the threads say %q", got, want)
	}
}

// checkList fails unless a list has these threads and no others, and its months add up to them.
func (w *world) checkList(list string, threads map[string]rows.Item) {
	w.Helper()
	if n := len(w.partition("L#" + list)); n != len(threads) {
		w.Errorf("%d threads are in %s, not %d", n, list, len(threads))
	}
	want, fingerprint := lists.Totals{Total: int64(len(threads))}, uint64(0)
	for id, thread := range threads {
		at, _ := strconv.ParseInt(thread["lastAt"].(*types.AttributeValueMemberN).Value, 10, 64)
		key := rows.ThreadInList(w.account, list, id, time.UnixMilli(at))
		if text(w.row(key)[rows.Rev]) != text(thread[rows.Rev]) {
			w.Errorf("the row in %s isn't as the thread is", list)
		}
		if is(thread["unread"]) {
			want.Unread++
		}
		fingerprint += uint64(lists.Fingerprint(id, text(thread[rows.Rev])))
	}
	totals, err := lists.Sum(w.Context(), w.client, threadstest.Table, w.account, list)
	if err != nil {
		w.Fatal(err)
	}
	if totals != want {
		w.Errorf("the months of %s say %v, not %v", list, totals, want)
	}
	sum := new(big.Int)
	for _, month := range w.partition("MONTH#" + list) {
		n, _ := new(big.Int).SetString(month["fingerprint"].(*types.AttributeValueMemberN).Value, 10)
		sum.Add(sum, n)
	}
	if sum.And(sum, new(big.Int).SetUint64(1<<64-1)); sum.Uint64() != fingerprint {
		w.Errorf("the fingerprint of %s isn't its threads'", list)
	}
}

const (
	in  = contract.DirectionIn
	out = contract.DirectionOut
)

var start = threadstest.At

func TestMarkingReadAndUnread(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		older, newer := w.said("c", in, start), w.said("c", in, start.Add(time.Hour))
		if older.ThreadID != newer.ThreadID {
			t.Fatal("the messages aren't in one thread")
		}
		id := newer.ThreadID
		w.answered("c", id, start.Add(2*time.Hour))
		w.check(1, id)
		before := w.row(rows.ThreadKey(w.account, id))

		got := w.one("k1", Change{Thread: id, Read: new(true), Arrived: 2})
		after := w.row(rows.ThreadKey(w.account, id))
		if got.Unread || got.ID != id || got.Rev != text(after[rows.Rev]) || got.Rev == text(before[rows.Rev]) || got.Count != 3 || got.Place != "inbox" {
			t.Errorf("the reply is %+v", got)
		}
		if text(after["contentRev"]) != text(before["contentRev"]) {
			t.Error("contentRev changed, so it would get a new summary")
		}
		if !w.isRead(newer.MessageID) || !w.isRead(older.MessageID) {
			t.Error("not every message is read")
		}
		w.check(0, id)

		if got := w.one("k2", Change{Thread: id, Read: new(false)}); !got.Unread {
			t.Error("the reply says it is read")
		}
		if w.isRead(newer.MessageID) || !w.isRead(older.MessageID) {
			t.Error("it isn't the last message that came in that is unread, and only that")
		}
		w.check(1, id)

		log := w.changesOf()
		if len(log) != 2 {
			t.Fatalf("there are %d rows in the log, not 2", len(log))
		}
		for _, row := range log {
			threads, messages := row["threads"].(*types.AttributeValueMemberL).Value, row["messages"].(*types.AttributeValueMemberL).Value
			if len(threads) != 1 || text(threads[0]) != id || len(messages) != 0 {
				t.Error("the log doesn't say what changed")
			}
		}
	})
}

// The done-when of the step. The repeat comes after another change, and must not undo that.
func TestARepeatChangesNothing(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		read := Change{Thread: id, Read: new(true), Arrived: 1}
		w.one("k1", read)
		w.one("k2", Change{Thread: id, Read: new(false)})
		before := w.row(rows.ThreadKey(w.account, id))
		if got := w.one("k1", read); !got.Unread || got.Rev != text(before[rows.Rev]) {
			t.Error("the repeat changed the thread, or doesn't give it as it is now")
		}
		if n := len(w.changesOf()); n != 2 {
			t.Errorf("there are %d changes, not 2", n)
		}
		w.check(1, id)
	})
}

// What changes nothing is remembered too. Otherwise its repeat would undo what came between.
func TestARepeatOfWhatWasSoAlready(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		before := w.row(rows.ThreadKey(w.account, id))
		if got := w.one("k1", Change{Thread: id, Read: new(false)}); !got.Unread || got.Rev != text(before[rows.Rev]) {
			t.Error("the thread changed, though it was unread")
		}
		w.one("k2", Change{Thread: id, Read: new(true), Arrived: 1})
		if got := w.one("k1", Change{Thread: id, Read: new(false)}); got.Unread {
			t.Error("the repeat undid another change")
		}
		w.check(0, id)
	})
}

func TestRepeatsAtOnce(t *testing.T) {
	everywhere(t, dynamotest.Faults{Conflict: 0.1}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		for round := range 10 {
			key, read := "k"+strconv.Itoa(round), round%2 == 0
			revs := make([]string, 4)
			var group sync.WaitGroup
			for i := range revs {
				group.Go(func() {
					results, err := w.modifier().Do(t.Context(), key, []Change{{Thread: id, Read: &read, Arrived: 1}})
					if err != nil || results[0].Thread == nil || results[0].Thread.Unread == read {
						t.Errorf("a repeat failed, or the thread isn't as asked: %v", err)
						return
					}
					revs[i] = results[0].Thread.Rev
				})
			}
			group.Wait()
			for _, rev := range revs {
				if rev != revs[0] {
					t.Error("the thread changed twice")
				}
			}
			if n := len(w.changesOf()); n != round+1 {
				t.Fatalf("there are %d changes, not %d", n, round+1)
			}
		}
		w.check(1, id)
	})
}

func TestAKeyOfAnotherRequest(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		w.one("k1", Change{Thread: id, Read: new(true), Arrived: 1})
		for name, changes := range map[string][]Change{
			"unread":          {{Thread: id, Read: new(false)}},
			"another arrived": {{Thread: id, Read: new(true), Arrived: 2}},
			"another thread":  {{Thread: "other", Read: new(true), Arrived: 1}},
			"more threads":    {{Thread: id, Read: new(true), Arrived: 1}, {Thread: "other", Read: new(false)}},
		} {
			if _, err := w.modifier().Do(t.Context(), "k1", changes); !errors.Is(err, repeats.ErrKeyUsed) {
				t.Errorf("%s: the error is %v", name, err)
			}
		}
		w.check(0, id)

		// A day later the key is free, though DynamoDB hasn't removed its row.
		m := w.modifier()
		m.now = func() time.Time { return time.Now().Add(repeats.Kept + time.Second) }
		if results, err := m.Do(t.Context(), "k1", []Change{{Thread: id, Read: new(false)}}); err != nil || !results[0].Thread.Unread {
			t.Errorf("the key isn't free after a day: %v", err)
		}
		w.check(1, id)
	})
}

// What is remembered has nothing of a message in it.
func TestWhatIsRemembered(t *testing.T) {
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	id := w.said("c", in, start).ThreadID
	w.one("k1", Change{Thread: id, Read: new(true), Arrived: 1})
	row := w.row(rows.RequestKey("a1", "k1"))
	if len(row) != 5 || row["request"] == nil || row[rows.Rev] == nil {
		t.Errorf("the row has %d fields, not its key, the request's hash, rev and ttl", len(row))
	}
	ttl, _ := row[rows.TTL].(*types.AttributeValueMemberN)
	if ttl == nil {
		t.Fatal("the row never goes")
	}
	seconds, _ := strconv.ParseInt(ttl.Value, 10, 64)
	if left := time.Until(time.Unix(seconds, 0)); left < 23*time.Hour || left > 25*time.Hour {
		t.Errorf("the row goes after %v", left)
	}
}

// A message that the person missed stays unread, and so does the thread. All that they knew of are read, also if messages of
// their own come after those.
func TestAMessageThatCameMeanwhile(t *testing.T) {
	for _, replies := range []int{0, 1, 25} {
		t.Run(fmt.Sprint(replies), func(t *testing.T) {
			everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
				oldest, known := w.said("c", in, start), w.said("c", in, start.Add(time.Second))
				at := start.Add(time.Second)
				for range replies {
					at = at.Add(time.Second)
					w.answered("c", known.ThreadID, at)
				}
				missed := w.said("c", in, at.Add(time.Millisecond))
				id := missed.ThreadID
				before := w.row(rows.ThreadKey(w.account, id))

				got := w.one("k1", Change{Thread: id, Read: new(true), Arrived: 2})
				if !got.Unread || got.Rev == text(before[rows.Rev]) {
					t.Error("the thread is read, or its rev is the same though a message changed")
				}
				if !w.isRead(oldest.MessageID) || !w.isRead(known.MessageID) || w.isRead(missed.MessageID) {
					t.Error("it isn't the messages that the person knew of that are read, and only those")
				}
				w.check(1, id)

				if got := w.one("k2", Change{Thread: id, Read: new(true), Arrived: 3}); got.Unread {
					t.Error("the thread is unread, though the person knew of everything")
				}
				w.check(0, id)
			})
		})
	}
}

// Nothing had come in that the person knew of.
func TestNothingThatCameWasSeen(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		w.said("c", out, start)
		id := w.said("c", in, start.Add(time.Hour)).ThreadID
		before := w.row(rows.ThreadKey(w.account, id))
		if got := w.one("k1", Change{Thread: id, Read: new(true), Arrived: 0}); !got.Unread || got.Rev != text(before[rows.Rev]) {
			t.Error("the thread changed")
		}
		w.check(1, id)
	})
}

// A client's copy can be older than the read state. Marking read what it saw mustn't make a thread unread.
func TestAThreadThatIsReadStaysRead(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		known := w.said("c", in, start)
		id := w.said("c", in, start.Add(time.Hour)).ThreadID
		w.one("k1", Change{Thread: id, Read: new(true), Arrived: 2})
		if got := w.one("k2", Change{Thread: id, Read: new(true), Arrived: 1}); got.Unread || !w.isRead(known.MessageID) {
			t.Error("the thread is unread, or the one that the person knew of is")
		}
		w.check(0, id)
	})
}

func TestAThreadThatNothingCameTo(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", out, start).ThreadID
		for i, c := range []Change{{Thread: id, Read: new(false)}, {Thread: id, Read: new(true), Arrived: 1}} {
			if w.one("k"+strconv.Itoa(i), c).Unread {
				t.Error("the thread is unread")
			}
		}
		w.check(0, id)
	})
}

// One stored before step 4.4 doesn't say which message came in last. It can be marked read, but not unread again.
func TestAThreadFromBeforePositions(t *testing.T) {
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	id := w.said("c", in, start).ThreadID
	row := w.row(rows.ThreadKey("a1", id))
	delete(row, "lastIn")
	w.put(row)
	for i, read := range []bool{true, false} {
		if got := w.one("k"+strconv.Itoa(i), Change{Thread: id, Read: &read, Arrived: 1}); got.Unread {
			t.Errorf("the thread is unread, after read was %t", read)
		}
	}
}

func TestAThreadThatIsNotThere(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		changes := []Change{{Thread: "nosuchthread", Read: new(true), Arrived: 1}, {Thread: id, Read: new(true), Arrived: 1}}
		for _, what := range []string{"first", "repeat"} {
			got := w.do("k1", changes...)
			if got[0].Thread != nil || got[1].Thread == nil || got[1].Thread.Unread {
				t.Errorf("%s: the results aren't none and then a thread that is read", what)
			}
		}
		w.check(0, id)
	})
}

// transactions gives how many rows each transaction had.
func transactions(requests []dynamotest.Request) (sizes []int) {
	for _, r := range requests {
		if r.Operation == "TransactWriteItems" {
			sizes = append(sizes, len(r.Body["TransactItems"].([]any)))
		}
	}
	return sizes
}

// This is the most rows that marking can change: no two threads share a month. DynamoDB takes 100.
func TestTheMostThreadsFitInATransaction(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := newWorld(t, "a1", table)
	var changes []Change
	var ids []string
	for n := range 10 {
		at := time.Date(2026, time.Month(n+1), 1, 0, 0, 0, 0, time.UTC)
		id := w.said("c"+strconv.Itoa(n), in, at).ThreadID
		ids = append(ids, id)
		changes = append(changes, Change{Thread: id, Read: new(true), Arrived: 1})
	}
	had := len(table.Requests())
	for i, got := range w.do("k1", changes...) {
		if got.Thread == nil || got.Thread.ID != ids[i] || got.Thread.Unread {
			t.Errorf("thread %d isn't in its place, or isn't read", i)
		}
	}
	// The key, the log, and for each thread: itself, and a row and a month in each of three lists.
	if got := transactions(table.Requests()[had:]); !slices.Equal(got, []int{72}) {
		t.Errorf("the transactions have %v rows, not 72 in one", got)
	}
	w.check(0, ids...)
}

func TestLosingEveryTime(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	lose := false
	w := newWorld(t, "a1", dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if lose && r.Operation == "TransactWriteItems" {
			return dynamotest.Cancelled("TransactionConflict")
		}
		return table.Answer(r)
	}))
	id := w.said("c", in, start).ThreadID
	lose = true
	if _, err := w.modifier().Do(t.Context(), "k1", []Change{{Thread: id, Read: new(true), Arrived: 1}}); !errors.Is(err, commit.ErrConflict) {
		t.Errorf("the error is %v", err)
	}
	w.check(1, id)
}

// Messages arrive while others mark the threads. In the end everything agrees, and no message is read that nobody saw.
func TestMarkingWhileMessagesArrive(t *testing.T) {
	everywhere(t, dynamotest.Faults{Conflict: 0.05}, func(t *testing.T, w *world) {
		first, second := w.said("c", in, start).ThreadID, w.said("d", in, start).ThreadID
		done := make(chan struct{})
		var group sync.WaitGroup
		for person := range 3 {
			group.Go(func() {
				for n := 0; ; n++ {
					select {
					case <-done:
						return
					default:
					}
					changes := []Change{{Thread: first, Read: new(n%3 != 0), Arrived: 1}, {Thread: second, Read: new(n%2 == 0), Arrived: 1}}
					key := fmt.Sprintf("p%d-%d", person, n)
					if _, err := w.modifier().Do(t.Context(), key, changes); err != nil && !errors.Is(err, commit.ErrConflict) {
						t.Error(err)
						return
					}
				}
			})
		}
		var arrived []string
		for n := range 10 {
			at := start.Add(time.Duration(n+1) * time.Minute)
			arrived = append(arrived, w.said("c", in, at).MessageID, w.said("d", in, at).MessageID)
		}
		close(done)
		group.Wait()
		for _, message := range arrived {
			if w.isRead(message) {
				t.Error("a message is read that the person missed")
			}
		}
		w.check(2, first, second)
	})
}
