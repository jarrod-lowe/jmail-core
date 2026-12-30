package commit

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math/big"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func TestRace(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{Conflict: 0.1, LostReply: 0.05})
	race(t, table.Config(), tableName)
}

// This is the same test against DynamoDB Local, if DYNAMODB_LOCAL has its address, such as
// http://localhost:8000.
func TestRaceOnDynamoDBLocal(t *testing.T) {
	address := os.Getenv("DYNAMODB_LOCAL")
	if address == "" {
		t.Skip("DYNAMODB_LOCAL is not set")
	}
	config := aws.Config{
		Region: "ap-southeast-2", BaseEndpoint: &address,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "madeup", SecretAccessKey: "madeup"}, nil
		}),
	}
	name := fmt.Sprintf("race-%d", time.Now().UnixNano())
	_, err := dynamodb.NewFromConfig(config).CreateTable(t.Context(), &dynamodb.CreateTableInput{
		TableName: &name, BillingMode: types.BillingModePayPerRequest,
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String(rows.PK), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String(rows.SK), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String(rows.PK), KeyType: types.KeyTypeHash},
			{AttributeName: aws.String(rows.SK), KeyType: types.KeyTypeRange},
		},
	})
	must(t, err)
	race(t, config, name)
}

// race makes random changes, like those that jmail will, all at once on a few threads. Then it checks
// that the rows agree with each other, and with what each change was told.
func race(t *testing.T, config aws.Config, table string) {
	seed := uint64(time.Now().UnixNano())
	t.Logf("the seed is %d", seed)
	client := dynamodb.NewFromConfig(quick(config))

	const workers, each = 12, 50
	saved := make([][]string, workers)
	var group sync.WaitGroup
	for w := range workers {
		random := rand.New(rand.NewPCG(seed, uint64(w)))
		group.Go(func() {
			c := New(client, table, "a1", Nobody)
			if w == 0 { // gives up at the first conflict, so that there are some that did
				c.wait = func(context.Context, int) error { return ErrConflict }
			}
			for n := range each {
				change := changer{id: fmt.Sprintf("%02d-%03d", w, n), random: random}
				decide := change.pick()
				err := c.Do(t.Context(), decide)
				switch {
				case err == nil:
					saved[w] = append(saved[w], change.id)
				case errors.Is(err, errNothing), errors.Is(err, ErrConflict):
				default:
					t.Errorf("change %s: %v", change.id, err)
				}
			}
		})
	}
	group.Wait()
	check(t, scan(t, client, table), slices.Concat(saved...))
}

var errNothing = errors.New("there is nothing to change")

// changer makes one change. Its own choices are made once, so that a change that starts again is the same.
type changer struct {
	id     string
	random *rand.Rand
}

func (c *changer) pick() func(context.Context, *Tx) error {
	threadKey := fmt.Sprintf("A#a1#K#sample#%d", c.random.IntN(4))
	month := c.random.IntN(2)
	place := []string{"inbox", "archive", "trash"}[c.random.IntN(3)]
	n := c.random.IntN(20)
	var decide func(context.Context, *Tx) error
	switch {
	case n < 7:
		decide = func(ctx context.Context, tx *Tx) error { return c.arrive(ctx, tx, threadKey, month) }
	case n < 11:
		decide = func(ctx context.Context, tx *Tx) error { return c.move(ctx, tx, threadKey, place) }
	case n < 13:
		decide = func(ctx context.Context, tx *Tx) error { return c.remove(ctx, tx, threadKey) }
	default:
		decide = func(ctx context.Context, tx *Tx) error { return c.address(ctx, tx, n%2 == 0, n%3 == 0) }
	}
	return func(ctx context.Context, tx *Tx) error {
		if err := decide(ctx, tx); err != nil {
			return err
		}
		tx.Log(rows.Item{"change": rows.Text(c.id)})
		time.Sleep(2 * time.Millisecond) // so that others get in between more often
		return nil
	}
}

// arrive adds a message to the thread that its key leads to, or to a new one.
func (c *changer) arrive(ctx context.Context, tx *Tx, threadKey string, month int) error {
	found, err := tx.Get(ctx, threadKey, "META")
	if err != nil {
		return err
	}
	thread := str(found, "thread")
	var old rows.Item
	if found == nil {
		thread = "t" + c.id
		tx.Put(item(threadKey, "META", "thread", thread))
	}
	if old, err = tx.Get(ctx, "A#a1#T#"+thread, "META"); err != nil {
		return err
	}
	if (old == nil) != (found == nil) {
		return errNothing // the thread went between the two reads
	}
	lastAt := fmt.Sprintf("2026-%02d#%s", month+1, c.id)
	next := item("A#a1#T#"+thread, "META", "key", threadKey, "place", "inbox", "lastAt", max(lastAt, str(old, "lastAt")))
	next["messages"] = &types.AttributeValueMemberL{Value: append(messages(old), rows.Text("m"+c.id))}
	tx.PutUnread(item("A#a1#M#m"+c.id, "META", "thread", thread))
	save(tx, thread, old, next)
	return nil
}

func (c *changer) move(ctx context.Context, tx *Tx, threadKey, place string) error {
	thread, old, err := c.follow(ctx, tx, threadKey)
	if err != nil {
		return err
	}
	if str(old, "place") == place {
		return errNothing
	}
	next := item("A#a1#T#"+thread, "META", "key", threadKey, "place", place, "lastAt", str(old, "lastAt"))
	next["messages"] = old["messages"]
	save(tx, thread, old, next)
	return nil
}

func (c *changer) remove(ctx context.Context, tx *Tx, threadKey string) error {
	thread, old, err := c.follow(ctx, tx, threadKey)
	if err != nil {
		return err
	}
	tx.Delete(threadKey, "META")
	for _, m := range messages(old) {
		tx.DeleteUnread("A#a1#M#"+m.(*types.AttributeValueMemberS).Value, "META")
	}
	save(tx, thread, old, nil)
	return nil
}

func (c *changer) follow(ctx context.Context, tx *Tx, threadKey string) (string, rows.Item, error) {
	found, err := tx.Get(ctx, threadKey, "META")
	if err != nil {
		return "", nil, err
	}
	if found == nil {
		return "", nil, errNothing
	}
	thread := str(found, "thread")
	old, err := tx.Get(ctx, "A#a1#T#"+thread, "META")
	if err == nil && old == nil {
		err = errNothing // it went between the two reads
	}
	return thread, old, err
}

// address turns one of two addresses on or off. One of them must always be on, and only the check of the
// other, which isn't written, keeps it so.
func (c *changer) address(ctx context.Context, tx *Tx, first, on bool) error {
	mine, other := "one", "two"
	if !first {
		mine, other = other, mine
	}
	isOn := func(name string) (bool, error) {
		i, err := tx.Get(ctx, "A#a1#OWN", name)
		return str(i, "is") != "off", err // it starts on
	}
	mineOn, err := isOn(mine)
	if err != nil {
		return err
	}
	otherOn, err := isOn(other)
	if err != nil {
		return err
	}
	if !mineOn && !otherOn {
		tx.PutUnread(item("BOTH-OFF", c.id)) // saved only if it is really so
		return nil
	}
	if mineOn == on || !on && !otherOn {
		return errNothing
	}
	is := "off"
	if on {
		is = "on"
	}
	tx.Put(item("A#a1#OWN", mine, "is", is))
	return nil
}

func messages(thread rows.Item) []types.AttributeValue {
	l, _ := thread["messages"].(*types.AttributeValueMemberL)
	if l == nil {
		return nil
	}
	return slices.Clone(l.Value)
}

// save writes a thread's row, its label rows and their months. The thread is gone if next is nil.
func save(tx *Tx, thread string, old, next rows.Item) {
	if old != nil {
		for _, list := range lists(old) {
			tx.DeleteUnread("A#a1#L#"+list, str(old, "lastAt")+"#"+thread)
			tx.Add("A#a1#MONTH#"+list, str(old, "lastAt")[:7], map[string]int64{"total": -1, "sum": -hash(thread, str(old, "rev"))})
		}
	}
	if next == nil {
		tx.Delete("A#a1#T#"+thread, "META")
		return
	}
	tx.Put(next)
	for _, list := range lists(next) {
		tx.PutUnread(item("A#a1#L#"+list, str(next, "lastAt")+"#"+thread))
		tx.Add("A#a1#MONTH#"+list, str(next, "lastAt")[:7], map[string]int64{"total": 1, "sum": hash(thread, tx.Rev())})
	}
}

func lists(thread rows.Item) []string {
	place := str(thread, "place")
	if place == "trash" {
		return []string{place}
	}
	return []string{place, "all"}
}

func hash(thread, rev string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(thread + "#" + rev))
	return int64(h.Sum64())
}

func check(t *testing.T, all map[key]rows.Item, saved []string) {
	t.Helper()
	logged := map[string]int{}
	inMessages, inThreads := 0, 0
	labels, wantLabels := 0, 0
	type month struct{ total, sum int64 }
	want := map[key]month{}
	for k, i := range all {
		switch {
		case k.pk == "A#a1#LOG":
			logged[str(i, "change")]++
		case k.pk == "BOTH-OFF":
			t.Error("both addresses were off")
		case has(k, "A#a1#L#"):
			labels++
		case has(k, "A#a1#M#"):
			inMessages++
			if all[key{"A#a1#T#" + str(i, "thread"), "META"}] == nil {
				t.Errorf("message %s is in no thread", k.pk)
			}
		case has(k, "A#a1#K#"):
			if all[key{"A#a1#T#" + str(i, "thread"), "META"}] == nil {
				t.Errorf("%s leads to no thread", k.pk)
			}
		case has(k, "A#a1#T#"):
			thread := k.pk[len("A#a1#T#"):]
			if str(all[key{str(i, "key"), "META"}], "thread") != thread {
				t.Errorf("the key of thread %s doesn't lead to it", thread)
			}
			for _, m := range messages(i) {
				inThreads++
				if str(all[key{"A#a1#M#" + m.(*types.AttributeValueMemberS).Value, "META"}], "thread") != thread {
					t.Errorf("a message of thread %s isn't in it", thread)
				}
			}
			for _, list := range lists(i) {
				wantLabels++
				if str(all[key{"A#a1#L#" + list, str(i, "lastAt") + "#" + thread}], "rev") != str(i, "rev") {
					t.Errorf("the row of thread %s in %s isn't as the thread is", thread, list)
				}
				m := key{"A#a1#MONTH#" + list, str(i, "lastAt")[:7]}
				was := want[m]
				want[m] = month{was.total + 1, was.sum + hash(thread, str(i, "rev"))}
			}
		}
	}
	if inMessages != inThreads || labels != wantLabels {
		t.Errorf("%d messages, and %d in threads; %d label rows, not %d", inMessages, inThreads, labels, wantLabels)
	}
	months := 0
	for k, i := range all {
		if !has(k, "A#a1#MONTH#") {
			continue
		}
		months++
		total, err := strconv.ParseInt(num(i, "total"), 10, 64)
		must(t, err)
		sum, ok := new(big.Int).SetString(num(i, "sum"), 10)
		if !ok {
			t.Fatalf("the sum of %v is %q", k, num(i, "sum"))
		}
		if got := (month{total, wrap(sum)}); got != want[k] {
			t.Errorf("%v is %v, not %v", k, got, want[k])
		}
	}
	for _, id := range saved {
		if logged[id] != 1 {
			t.Errorf("change %s was saved, and has %d log rows", id, logged[id])
		}
		delete(logged, id)
	}
	if len(logged) > 0 {
		t.Errorf("these changes gave an error, and were saved: %v", logged)
	}
	if len(saved) < 100 || months == 0 || inMessages == 0 {
		t.Errorf("too little happened: %d changes, %d months, %d messages", len(saved), months, inMessages)
	}
	t.Logf("%d changes, %d label rows, %d messages", len(saved), labels, inMessages)
}

func has(k key, start string) bool { return len(k.pk) > len(start) && k.pk[:len(start)] == start }

// wrap is a number modulo 2^64.
func wrap(n *big.Int) int64 {
	return int64(new(big.Int).And(n, new(big.Int).SetUint64(1<<64-1)).Uint64())
}
