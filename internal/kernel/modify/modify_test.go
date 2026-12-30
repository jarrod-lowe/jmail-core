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
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// world is a made-up AWS with one account, and the client that a person's call has for it.
type world struct {
	*testing.T
	*threadstest.World
	account string
	client  *dynamodb.Client
}

func newWorld(t *testing.T, account string, dynamo http.Handler) *world {
	w := &world{T: t, World: threadstest.NewOn(t, account, dynamo), account: account}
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

func (w *world) modifier() *Modifier { return New(w.client, threadstest.Table, w.account, "u1") }

func (w *world) do(key string, changes ...Change) []*lists.Thread {
	w.Helper()
	threads, err := w.modifier().Do(w.Context(), key, changes)
	if err != nil {
		w.Fatal(err)
	}
	if len(threads) != len(changes) {
		w.Fatalf("there are %d results for %d changes", len(threads), len(changes))
	}
	return threads
}

// one makes one change, to a thread that is there.
func (w *world) one(key string, c Change) lists.Thread {
	w.Helper()
	thread := w.do(key, c)[0]
	if thread == nil {
		w.Fatal("the thread isn't there")
	}
	return *thread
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
	newest := w.row(rows.ThreadKey(w.account, thread))["lastIn"]
	stored := w.said(conversation, in, at)
	if stored.ThreadID != thread {
		w.Fatal("the answer isn't in the thread")
	}
	w.Change(stored.MessageID, func(row rows.Item) { row["direction"], row["read"] = rows.Text(string(out)), yes(true) })
	row := w.row(rows.ThreadKey(w.account, thread))
	row["lastIn"] = newest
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
	return is(w.row(rows.MessageKey(w.account, message))["read"])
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

// check fails unless these threads agree with their messages, and the lists with them, and this many are unread.
func (w *world) check(unread int, threads ...string) {
	w.Helper()
	fingerprints := map[string]uint64{}
	unreads := 0
	for _, id := range threads {
		thread := w.row(rows.ThreadKey(w.account, id))
		in := []string{"inbox", "all"}
		if is(thread["unread"]) {
			unreads++
			in = append(in, "unread")
		}
		if newest := text(thread["lastIn"]); newest != "" {
			_, message, err := split(newest)
			if err != nil || w.isRead(message) == is(thread["unread"]) {
				w.Error("a thread isn't as its newest message that came in")
			}
		}
		at, _ := strconv.ParseInt(thread["lastAt"].(*types.AttributeValueMemberN).Value, 10, 64)
		for _, list := range in {
			key := rows.ThreadInList(w.account, list, id, time.UnixMilli(at))
			if text(w.row(key)[rows.Rev]) != text(thread[rows.Rev]) {
				w.Errorf("the row in %s isn't as the thread is", list)
			}
			fingerprints[list] += uint64(lists.Fingerprint(id, text(thread[rows.Rev])))
		}
	}
	if unreads != unread {
		w.Errorf("%d threads are unread, not %d", unreads, unread)
	}
	for list, total := range map[string]int{"inbox": len(threads), "all": len(threads), "unread": unread} {
		if n := len(w.partition("L#" + list)); n != total {
			w.Errorf("%d threads are in %s, not %d", n, list, total)
		}
		totals, err := lists.Sum(w.Context(), w.client, threadstest.Table, w.account, list)
		if err != nil {
			w.Fatal(err)
		}
		if want := (lists.Totals{Total: int64(total), Unread: int64(unread)}); totals != want {
			w.Errorf("the months of %s say %v, not %v", list, totals, want)
		}
		sum := new(big.Int)
		for _, month := range w.partition("MONTH#" + list) {
			n, _ := new(big.Int).SetString(month["fingerprint"].(*types.AttributeValueMemberN).Value, 10)
			sum.Add(sum, n)
		}
		if sum.And(sum, new(big.Int).SetUint64(1<<64-1)); sum.Uint64() != fingerprints[list] {
			w.Errorf("the fingerprint of %s isn't its threads'", list)
		}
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

		got := w.one("k1", Change{Thread: id, Read: true, Seen: start.Add(2 * time.Hour)})
		after := w.row(rows.ThreadKey(w.account, id))
		if got.Unread || got.ID != id || got.Rev != text(after[rows.Rev]) || got.Rev == text(before[rows.Rev]) || got.Count != 3 || got.Place != "inbox" {
			t.Errorf("the reply is %+v", got)
		}
		if text(after["contentRev"]) != text(before["contentRev"]) {
			t.Error("contentRev changed, so it would get a new summary")
		}
		if !w.isRead(newer.MessageID) || w.isRead(older.MessageID) {
			t.Error("it isn't the newest message that came in that is read, and only that")
		}
		w.check(0, id)

		if got := w.one("k2", Change{Thread: id}); !got.Unread {
			t.Error("the reply says it is read")
		}
		if w.isRead(newer.MessageID) {
			t.Error("the message is still read")
		}
		w.check(1, id)

		log := w.changesOf()
		if len(log) != 2 {
			t.Fatalf("there are %d rows in the log, not 2", len(log))
		}
		for _, row := range log {
			threads, messages := row["threads"].(*types.AttributeValueMemberL).Value, row["messages"].(*types.AttributeValueMemberL).Value
			if len(threads) != 1 || text(threads[0]) != id || len(messages) != 1 || text(messages[0]) != newer.MessageID {
				t.Error("the log doesn't say what changed")
			}
		}
	})
}

// The done-when of the step. The repeat comes after another change, and must not undo that.
func TestARepeatChangesNothing(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		read := Change{Thread: id, Read: true, Seen: start}
		w.one("k1", read)
		w.one("k2", Change{Thread: id})
		before := w.row(rows.ThreadKey(w.account, id))
		read.Seen = start.In(time.FixedZone("", 3600)) // the same moment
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
		if got := w.one("k1", Change{Thread: id}); !got.Unread || got.Rev != text(before[rows.Rev]) {
			t.Error("the thread changed, though it was unread")
		}
		w.one("k2", Change{Thread: id, Read: true, Seen: start})
		if got := w.one("k1", Change{Thread: id}); got.Unread {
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
					threads, err := w.modifier().Do(t.Context(), key, []Change{{Thread: id, Read: read, Seen: start}})
					if err != nil || threads[0] == nil || threads[0].Unread == read {
						t.Errorf("a repeat failed, or the thread isn't as asked: %v", err)
						return
					}
					revs[i] = threads[0].Rev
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
		w.one("k1", Change{Thread: id, Read: true, Seen: start})
		for name, changes := range map[string][]Change{
			"unread":         {{Thread: id}},
			"another seen":   {{Thread: id, Read: true, Seen: start.Add(time.Millisecond)}},
			"another thread": {{Thread: "other", Read: true, Seen: start}},
			"more threads":   {{Thread: id, Read: true, Seen: start}, {Thread: "other"}},
		} {
			if _, err := w.modifier().Do(t.Context(), "k1", changes); !errors.Is(err, ErrKeyUsed) {
				t.Errorf("%s: the error is %v", name, err)
			}
		}
		w.check(0, id)

		// A day later the key is free, though DynamoDB hasn't removed its row.
		m := w.modifier()
		m.now = func() time.Time { return time.Now().Add(remembered + time.Second) }
		if threads, err := m.Do(t.Context(), "k1", []Change{{Thread: id}}); err != nil || !threads[0].Unread {
			t.Errorf("the key isn't free after a day: %v", err)
		}
		w.check(1, id)
	})
}

// What is remembered has nothing of a message in it.
func TestWhatIsRemembered(t *testing.T) {
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	id := w.said("c", in, start).ThreadID
	w.one("k1", Change{Thread: id, Read: true, Seen: start})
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

// A message that the person hasn't seen stays unread, and so does the thread. The newest one that they saw is read. That
// is so too if messages of their own come after it, more than one page of them.
func TestAMessageThatCameMeanwhile(t *testing.T) {
	for _, replies := range []int{0, 1, pageSize + 5} {
		t.Run(fmt.Sprint(replies), func(t *testing.T) {
			everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
				oldest, seen := w.said("c", in, start), w.said("c", in, start.Add(time.Second))
				at := start.Add(time.Second)
				for range replies {
					at = at.Add(time.Second)
					w.answered("c", seen.ThreadID, at)
				}
				unseen := w.said("c", in, at.Add(time.Millisecond))
				id := unseen.ThreadID
				before := w.row(rows.ThreadKey(w.account, id))

				got := w.one("k1", Change{Thread: id, Read: true, Seen: at})
				if !got.Unread || got.Rev == text(before[rows.Rev]) {
					t.Error("the thread is read, or its rev is the same though a message changed")
				}
				if w.isRead(oldest.MessageID) || !w.isRead(seen.MessageID) || w.isRead(unseen.MessageID) {
					t.Error("it isn't the newest message that was seen that is read, and only that")
				}
				w.check(1, id)

				if got := w.one("k2", Change{Thread: id, Read: true, Seen: at.Add(time.Millisecond)}); got.Unread {
					t.Error("the thread is unread, though everything was seen")
				}
				w.check(0, id)
			})
		})
	}
}

// Nothing had come in by the time that the person says.
func TestNothingThatCameWasSeen(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		w.said("c", out, start)
		id := w.said("c", in, start.Add(time.Hour)).ThreadID
		before := w.row(rows.ThreadKey(w.account, id))
		for i, seen := range []time.Time{start, start.Add(-time.Hour), time.Unix(-1, 0), {}} {
			if got := w.one("k"+strconv.Itoa(i), Change{Thread: id, Read: true, Seen: seen}); !got.Unread || got.Rev != text(before[rows.Rev]) {
				t.Errorf("seen at %v: the thread changed", seen)
			}
		}
		w.check(1, id)
	})
}

// A client's copy can be older than the read state. Marking read what it saw mustn't make a thread unread.
func TestAThreadThatIsReadStaysRead(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		seen := w.said("c", in, start)
		id := w.said("c", in, start.Add(time.Hour)).ThreadID
		w.one("k1", Change{Thread: id, Read: true, Seen: start.Add(time.Hour)})
		if got := w.one("k2", Change{Thread: id, Read: true, Seen: start}); got.Unread || !w.isRead(seen.MessageID) {
			t.Error("the thread is unread, or the message that was seen is")
		}
		w.check(0, id)
	})
}

func TestAThreadThatNothingCameTo(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", out, start).ThreadID
		for i, c := range []Change{{Thread: id}, {Thread: id, Read: true, Seen: start}} {
			if w.one("k"+strconv.Itoa(i), c).Unread {
				t.Error("the thread is unread")
			}
		}
		w.check(0, id)
	})
}

// One stored before step 4.4 doesn't say which message is the newest, so it stays as it is.
func TestAThreadFromBeforePositions(t *testing.T) {
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	id := w.said("c", in, start).ThreadID
	row := w.row(rows.ThreadKey("a1", id))
	delete(row, "lastIn")
	w.put(row)
	if got := w.one("k1", Change{Thread: id, Read: true, Seen: start}); !got.Unread {
		t.Error("the thread is read")
	}
}

func TestAThreadThatIsNotThere(t *testing.T) {
	everywhere(t, dynamotest.Faults{}, func(t *testing.T, w *world) {
		id := w.said("c", in, start).ThreadID
		changes := []Change{{Thread: "nosuchthread", Read: true, Seen: start}, {Thread: id, Read: true, Seen: start}}
		for _, what := range []string{"first", "repeat"} {
			got := w.do("k1", changes...)
			if got[0] != nil || got[1] == nil || got[1].Unread {
				t.Errorf("%s: the results aren't none and then a thread that is read", what)
			}
		}
		w.check(0, id)
	})
}

// This is the most rows that a request can change: no two threads share a month. DynamoDB takes 100.
func TestTheMostThreadsFitInATransaction(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	w := newWorld(t, "a1", table)
	var changes []Change
	var ids []string
	for n := range 10 {
		at := time.Date(2026, time.Month(n+1), 1, 0, 0, 0, 0, time.UTC)
		id := w.said("c"+strconv.Itoa(n), in, at).ThreadID
		ids = append(ids, id)
		changes = append(changes, Change{Thread: id, Read: true, Seen: at})
	}
	had := len(table.Requests())
	for i, got := range w.do("k1", changes...) {
		if got == nil || got.ID != ids[i] || got.Unread {
			t.Errorf("thread %d isn't in its place, or isn't read", i)
		}
	}
	var transactions []int
	for _, r := range table.Requests()[had:] {
		if r.Operation == "TransactWriteItems" {
			transactions = append(transactions, len(r.Body["TransactItems"].([]any)))
		}
	}
	// The key, the log, and for each thread: itself, a message, and a row and a month in each of three lists.
	if len(transactions) != 1 || transactions[0] != 82 {
		t.Errorf("the transactions have %v rows, not 82 in one", transactions)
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
	if _, err := w.modifier().Do(t.Context(), "k1", []Change{{Thread: id, Read: true, Seen: start}}); !errors.Is(err, commit.ErrConflict) {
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
					changes := []Change{{Thread: first, Read: n%3 != 0, Seen: start}, {Thread: second, Read: n%2 == 0, Seen: start}}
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
				t.Error("a message is read that nobody had seen")
			}
		}
		w.check(2, first, second)
	})
}

func TestItsErrorsSayNothingOfAMessage(t *testing.T) {
	w := newWorld(t, "a1", dynamotest.NewTable(t, dynamotest.Faults{}))
	stored := w.said("c", in, start)
	w.Change(stored.MessageID, func(row rows.Item) { row["thread"] = rows.Text("elsewhere") })
	_, err := w.modifier().Do(t.Context(), "k1", []Change{{Thread: stored.ThreadID, Read: true, Seen: start}})
	if err == nil || strings.Contains(err.Error(), stored.ThreadID) || strings.Contains(err.Error(), stored.MessageID) {
		t.Errorf("the error is %v", err)
	}
	w.check(1, stored.ThreadID)
}
