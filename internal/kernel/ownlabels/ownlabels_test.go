package ownlabels

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit/committest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/names"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const account = "a1"

// world is an account, and what the clients that are open hear of it.
type world struct {
	*testing.T
	client *dynamodb.Client
	heard  *committest.Heard
}

func newWorld(t *testing.T, faults dynamotest.Faults) *world {
	t.Helper()
	return &world{t, dynamodb.NewFromConfig(dynamotest.NewTable(t, faults).Config()), &committest.Heard{}}
}

func (w *world) changer() *Changer { return New(w.client, "main", account, "u1", w.heard) }

func (w *world) create(key, name string) Label {
	w.Helper()
	label, err := w.changer().Create(w.Context(), key, name)
	if err != nil {
		w.Fatalf("make a label: %v", err)
	}
	return label
}

// has fails the test unless these are the names of the account's labels, in this order.
func (w *world) has(when string, want ...string) {
	w.Helper()
	labels, err := Read(w.Context(), w.client, "main", account)
	if err != nil {
		w.Fatal(err)
	}
	var names []string
	for _, l := range labels {
		names = append(names, l.Name)
	}
	if !slices.Equal(names, want) {
		w.Errorf("%s: the labels are %q, not %q", when, names, want)
	}
}

// rows are all those in the table whose partition key ends so.
func (w *world) rows(end string) []rows.Item {
	w.Helper()
	reply, err := w.client.Scan(w.Context(), &dynamodb.ScanInput{TableName: new("main")})
	if err != nil {
		w.Fatal(err)
	}
	return slices.DeleteFunc(reply.Items, func(row rows.Item) bool { return !strings.HasSuffix(text(row[rows.PK]), end) })
}

func fails(t *testing.T, what string, want error) func(Label, error) {
	return func(_ Label, err error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Errorf("%s: the error is %v, not %v", what, err, want)
		}
	}
}

func TestALabelsLife(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.has("at first")
	travel := w.create("k1", "travel")
	if !regexp.MustCompile(`^lb_[a-z2-7]{26}$`).MatchString(travel.ID) || travel.Name != "travel" || !travel.Deleted.IsZero() {
		t.Errorf("the label is %+v", travel)
	}
	w.heard.Expect(t, "made", "a1/")
	shops := w.create("k2", "Shops")
	w.heard.Expect(t, "another made", "a1/")
	w.has("two", "Shops", "travel")

	for range 2 { // the second changes nothing, so nobody hears of it
		if got, err := w.changer().Rename(t.Context(), shops.ID, " Z  shops "); err != nil || got != (Label{ID: shops.ID, Name: "Z shops"}) {
			t.Errorf("renamed, it is %+v, with the error %v", got, err)
		}
	}
	w.heard.Expect(t, "renamed twice", "a1/")
	w.has("renamed", "travel", "Z shops")

	for range 2 {
		if err := w.changer().Delete(t.Context(), travel.ID); err != nil {
			t.Fatal(err)
		}
	}
	w.heard.Expect(t, "deleted twice", "a1/")
	w.has("deleted", "Z shops")
	fails(t, "rename a deleted one", ErrNone)(w.changer().Rename(t.Context(), travel.ID, "x"))

	for range 2 {
		if got, err := w.changer().Restore(t.Context(), travel.ID, ""); err != nil || got != travel {
			t.Errorf("restored, it is %+v, with the error %v", got, err)
		}
	}
	w.heard.Expect(t, "restored twice", "a1/")
	w.has("restored", "travel", "Z shops")

	if n := len(w.rows("#LOG")); n != 5 {
		t.Errorf("there are %d rows in the log, not one for each change", n)
	}
}

func TestALabelThatIsNotThere(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	w.create("k1", "travel")
	// META is the key of the row beside the labels, and not of one.
	for _, id := range []string{"lb_" + strings.Repeat("a", 26), "META"} {
		fails(t, "rename", ErrNone)(w.changer().Rename(t.Context(), id, "x"))
		fails(t, "restore", ErrNone)(w.changer().Restore(t.Context(), id, ""))
		fails(t, "delete", ErrNone)(Label{}, w.changer().Delete(t.Context(), id))
	}
}

func TestNames(t *testing.T) {
	longest := strings.Repeat("é", 60)
	for name, tc := range map[string]struct{ given, want string }{
		"plain":                    {"Travel", "Travel"},
		"space around it":          {" \t Travel\n", "Travel"},
		"space in it":              {"My \u00a0\n  travel", "My travel"},
		"not composed":             {"Cafe\u0301", "Café"},
		"as long as it can be":     {longest, longest},
		"that, before it was NFC":  {strings.Repeat("e\u0301", 60), longest},
		"that, with space":         {" " + longest + " ", longest},
		"too long":                 {longest + "e", ""},
		"nothing":                  {"", ""},
		"only space":               {" \t\n", ""},
		"a control character":      {"a\x00b", ""},
		"another":                  {"a\u009bb", ""},
		"not UTF-8":                {"a\xff", ""},
		"HTML, which is only text": {"<b>&amp;", "<b>&amp;"},
	} {
		got, err := clean(tc.given)
		if got != tc.want || (tc.want == "") != errors.Is(err, ErrName) {
			t.Errorf("%s: the name is %q, with the error %v", name, got, err)
		}
	}
	w := newWorld(t, dynamotest.Faults{})
	id := w.create("k1", "Travel").ID
	fails(t, "make", ErrName)(w.changer().Create(t.Context(), "k2", " "))
	fails(t, "rename", ErrName)(w.changer().Rename(t.Context(), id, "\x00"))
	fails(t, "restore", ErrName)(w.changer().Restore(t.Context(), id, " "))
}

func TestNamesAreUnique(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	street := w.create("k1", "Große Straße")
	cafe := w.create("k2", "CAFÉ")
	for i, same := range []string{"Große Straße", "GROSSE STRASSE", "große  strasse", "cafe\u0301"} {
		fails(t, "make one that is there", ErrTaken)(w.changer().Create(t.Context(), fmt.Sprint("no", i), same))
	}
	fails(t, "rename to another's", ErrTaken)(w.changer().Rename(t.Context(), cafe.ID, "grosse strasse"))
	if got, err := w.changer().Rename(t.Context(), cafe.ID, "Café"); err != nil || got.Name != "Café" {
		t.Errorf("a label can't change the capitals of its own name: %v", err)
	}

	// The name of a deleted label is free. If it has gone, the label comes back with another.
	if err := w.changer().Delete(t.Context(), street.ID); err != nil {
		t.Fatal(err)
	}
	w.create("k3", "GROSSE STRASSE")
	fails(t, "restore when the name has gone", ErrTaken)(w.changer().Restore(t.Context(), street.ID, ""))
	fails(t, "restore with another that has gone", ErrTaken)(w.changer().Restore(t.Context(), street.ID, "CAFÉ"))
	w.has("not restored", "Café", "GROSSE STRASSE")
	for range 2 {
		if got, err := w.changer().Restore(t.Context(), street.ID, " Street "); err != nil || got != (Label{ID: street.ID, Name: "Street"}) {
			t.Errorf("restored with another name, it is %+v, with the error %v", got, err)
		}
	}
	w.has("restored", "Café", "GROSSE STRASSE", "Street")

	// It isn't deleted, so there is nothing to restore, and that isn't a way to rename it.
	if got, err := w.changer().Restore(t.Context(), street.ID, "Road"); err != nil || got.Name != "Street" {
		t.Errorf("restored though it is there, it is %+v, with the error %v", got, err)
	}
}

func TestTheOrder(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	for i, name := range []string{"b", "C", "a", "É", "B2", "e"} {
		w.create(fmt.Sprint(i), name)
	}
	w.has("mixed capitals", "a", "b", "B2", "C", "e", "É")
	same := []Label{{ID: "lb_b", Name: "x"}, {ID: "lb_a", Name: "X"}} // which only a bug could make
	sortByName(same)
	if same[0].ID != "lb_a" {
		t.Error("labels of one name aren't in the order of their IDs")
	}
}

func TestARepeatMakesNoSecond(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	first := w.create("k1", "Travel")
	w.heard.Expect(t, "made", "a1/")
	if again := w.create("k1", "Travel"); again != first {
		t.Errorf("a repeat gives %+v", again)
	}
	w.heard.Expect(t, "a repeat")
	fails(t, "the key with another name", repeats.ErrKeyUsed)(w.changer().Create(t.Context(), "k1", "Shops"))
	fails(t, "the key with other capitals", repeats.ErrKeyUsed)(w.changer().Create(t.Context(), "k1", "travel"))

	// It gives the label as it is now, though the name could be made again.
	if _, err := w.changer().Rename(t.Context(), first.ID, "Trips"); err != nil {
		t.Fatal(err)
	}
	if again := w.create("k1", "Travel"); again != (Label{ID: first.ID, Name: "Trips"}) {
		t.Errorf("after a new name, a repeat gives %+v", again)
	}
	if err := w.changer().Delete(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	if again := w.create("k1", "Travel"); again.ID != first.ID || time.Since(again.Deleted).Abs() > time.Minute {
		t.Errorf("after it was deleted, a repeat gives %+v", again)
	}
	w.has("after the repeats")

	// A day later the key is free, though DynamoDB hasn't removed its row.
	c := w.changer()
	c.now = func() time.Time { return time.Now().Add(repeats.Kept + time.Second) }
	if later, err := c.Create(t.Context(), "k1", "Travel"); err != nil || later.ID == first.ID {
		t.Errorf("a day later the key gives %+v, with the error %v", later, err)
	}
}

// A request that was refused isn't remembered, so its key works once the name is free.
func TestARefusedRequestIsNotRemembered(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	first := w.create("k1", "Travel")
	fails(t, "taken", ErrTaken)(w.changer().Create(t.Context(), "k2", "Travel"))
	if err := w.changer().Delete(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	if again := w.create("k2", "Travel"); again.ID == first.ID {
		t.Error("it is the deleted label")
	}
}

func TestTheMostLabels(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{})
	var last Label
	for i := range most {
		last = w.create(fmt.Sprint(i), fmt.Sprint("label ", i))
	}
	fails(t, "one more", ErrTooMany)(w.changer().Create(t.Context(), "more", "one more"))
	if err := w.changer().Delete(t.Context(), last.ID); err != nil {
		t.Fatal(err)
	}
	fails(t, "one more, after one was deleted", ErrTooMany)(w.changer().Create(t.Context(), "more", "one more"))
	if _, err := w.changer().Restore(t.Context(), last.ID, ""); err != nil {
		t.Errorf("a full account can't restore a label: %v", err)
	}
	if again := w.create("0", "label 0"); again.Name != "label 0" {
		t.Error("a full account can't repeat a request")
	}
}

// Nothing goes wrong whatever happens at once, and whatever DynamoDB does. Each worker makes, renames, deletes and restores
// labels of the same few names, and a client's repeats come at once.
func TestChangesAtOnce(t *testing.T) {
	w := newWorld(t, dynamotest.Faults{Conflict: 0.05})
	some := []string{"one", "ONE", "two", "Two", "three"}
	var group sync.WaitGroup
	for n := range 8 {
		group.Go(func() {
			for i := range 12 {
				name := some[(n+i)%len(some)]
				label, err := w.changer().Create(t.Context(), fmt.Sprint(n/2, "-", i), name) // two workers have each key
				switch {
				case err == nil && i%3 == 0:
					_, err = w.changer().Rename(t.Context(), label.ID, some[(n+i+1)%len(some)])
				case err == nil && i%3 == 1:
					if err = w.changer().Delete(t.Context(), label.ID); err == nil {
						_, err = w.changer().Restore(t.Context(), label.ID, "")
					}
				case err == nil:
					err = w.changer().Delete(t.Context(), label.ID)
				}
				if err != nil && !errors.Is(err, ErrTaken) && !errors.Is(err, ErrNone) && !errors.Is(err, commit.ErrConflict) && !errors.Is(err, repeats.ErrKeyUsed) {
					t.Errorf("the error is %v", err)
				}
				labels, err := Read(t.Context(), w.client, "main", account)
				if err != nil {
					t.Error(err)
				}
				for j := 1; j < len(labels); j++ {
					if names.Folded(labels[j].Name) == names.Folded(labels[j-1].Name) {
						t.Error("two labels have one name")
					}
				}
			}
		})
	}
	group.Wait()
}

// Another change goes through at the worst moment, just after this one read the labels. So this one mustn't go by those.
func TestAChangeJustAfterTheLabelsWereRead(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	other := &world{t, dynamodb.NewFromConfig(table.Config()), &committest.Heard{}}
	done := false
	between := dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		status, body := table.Answer(r)
		if r.Operation == "Query" && !done {
			done = true
			other.create("k1", "Travel")
		}
		return status, body
	})
	w := &world{t, dynamodb.NewFromConfig(between.Config()), other.heard}
	fails(t, "a name that was free until just then", ErrTaken)(w.changer().Create(t.Context(), "k2", "travel"))
	w.has("after both", "Travel")
}

// The same request several times at once makes one label, and each gets it. None is told that the name is taken.
func TestRepeatsAtOnce(t *testing.T) {
	for range 20 {
		w := newWorld(t, dynamotest.Faults{})
		got, errs := make([]Label, 5), make([]error, 5)
		var group sync.WaitGroup
		for i := range got {
			group.Go(func() { got[i], errs[i] = w.changer().Create(t.Context(), "k1", "Travel") })
		}
		group.Wait()
		for i := range got {
			if errs[i] != nil || got[i] != got[0] {
				t.Fatalf("one gets %+v and the error %v, and another %+v", got[i], errs[i], got[0])
			}
		}
		w.has("after repeats at once", "Travel")
	}
}

// The log goes to others, and the row of a request and the errors can be shown, so none of them has a name.
func TestANameIsOnlyInItsLabel(t *testing.T) {
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	w := newWorld(t, dynamotest.Faults{})
	label := w.create("k1", "secret")
	_, taken := w.changer().Create(t.Context(), "k2", "Secret")
	_, used := w.changer().Create(t.Context(), "k1", "secret too")
	_, wrong := w.changer().Create(t.Context(), "k3", "secret\x00")
	if said := log.String() + fmt.Sprint(taken, used, wrong); strings.Contains(strings.ToLower(said), "secret") {
		t.Errorf("the log and the errors say %q", said)
	}
	for _, end := range []string{"#LOG", "#IDEM"} {
		found := w.rows(end)
		if len(found) != 1 {
			t.Fatalf("there are %d rows in %s", len(found), end)
		}
		for name, value := range found[0] {
			if v, ok := value.(*types.AttributeValueMemberS); ok && strings.Contains(v.Value, "secret") {
				t.Errorf("%s has the name in %s", end, name)
			}
		}
	}
	row := w.rows("#LOG")[0]
	changed, _ := row["labels"].(*types.AttributeValueMemberL)
	if changed == nil || len(changed.Value) != 1 || text(changed.Value[0]) != label.ID || text(row["who"]) != "user#u1" {
		t.Error("the log doesn't say which label changed, or who did it")
	}
}
