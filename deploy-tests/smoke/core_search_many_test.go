// This is the proof that filters find what they should among many messages, where AWS would leave some out and not say so.
// "The proof" in docs/design/SEARCH-DESIGN.md says what it has found.
//
// It runs only when somebody asks for it, in test, and with an AWS login that can write to core's table there. The pipeline's
// own can't:
//
//	SEARCH_PROOF=filters rdk-managed/pipeline/deploy-tests.sh test
//
// It writes the rows of an account of its own, and makes the tests' login a member of that while it runs.
//
// The first time, it stores about 1,600 short messages in that account, which stay there. That takes minutes and costs about
// 15 US cents. After that it asks about ten questions, which are 2 US cents, as nearly all are reranked.
package smoke_test

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/addresses"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
	"github.com/jarrod-lowe/jmail-core/typekit"
	"golang.org/x/sync/errgroup"
)

const (
	manyEnvironment = "test" // the only one that this is for
	manyAccount     = "madeup4"
	manyAddress     = "proof@madeup.example"
	// manyMember is how long the tests' login is a member at most, if a run is killed before it can end that.
	manyMember = time.Hour
	// manyTidy is what is left of the tests' time when this stops storing messages. To run it again goes on.
	manyTidy = 4 * time.Minute

	manyKey    = "search-many-1" // another number stores all of them again, beside the old ones
	manyDays   = 60
	manyFiller = 1540
	manyAtOnce = 8 // messages to store at the same time
	manyLabel  = "Appointments"
)

var manyStart = time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)

// manyMessage is one of them. Each has two vectors, as each has a subject and a short text.
type manyMessage struct {
	id, sender, subject, text string
	at                        time.Time
	labelled                  bool
}

func (m manyMessage) message() string {
	return intake.MessageID(manyAccount, madeuptype.Sample, manyKey+"-"+m.id)
}

// The needles, each with a question that has none of its words.
const (
	askOldest   = "a sick pet"
	askMiddle   = "the heating has to be repaired"
	askNewest   = "a party for an elderly relative"
	askSender   = "stranded because of a travel delay"
	askLabelled = "when to see somebody about my teeth"
)

// manyNeedles are those that questions are for, and the near misses of the one with a label.
func manyNeedles() []manyMessage {
	day := func(n int) time.Time { return manyStart.AddDate(0, 0, n).Add(13*time.Hour + 30*time.Second) }
	all := []manyMessage{
		{id: "oldest", sender: "mere", at: day(0), subject: "Whiskers", text: "Our cat has not eaten since Tuesday, and the vet wants to see her."},
		{id: "middle", sender: "ana", at: day(20), subject: "The boiler", text: "The plumber says it leaks, and that a new one is needed before winter."},
		{id: "newest", sender: "tane", at: day(manyDays - 1), subject: "Grandma turns ninety", text: "Lunch is at the bowling club, and everybody brings a cake."},
		{id: "sender", sender: "busy", at: day(31), subject: "Still at the airport", text: "My flight home was cancelled, so I am sleeping on a bench tonight."},
		{id: "labelled", sender: "smile", at: day(25), subject: "Your dentist", text: "Your check-up is on the fourteenth at nine.", labelled: true},
	}
	for i := range 8 {
		all = append(all, manyMessage{
			id: fmt.Sprint("miss-", i), sender: "smile", at: day(21 + i), subject: "Your dentist", text: fmt.Sprintf("Your check-up is on the %d at nine.", 10+i),
		})
	}
	return all
}

// manyFillers are all the others: some on each day, and many on a few busy ones. They are about things, and where those are.
func manyFillers() []manyMessage {
	colours := []string{"red", "blue", "green", "yellow", "brown", "grey", "white", "black", "orange", "purple", "silver"}
	things := []string{"chair", "bucket", "ladder", "lamp", "kettle", "rope", "basket", "hammer", "blanket", "mirror", "drum", "barrel", "clock"}
	where := []string{"in the shed", "behind the gate", "on the top shelf", "under the stairs", "by the back door", "in the garage", "on the veranda"}
	all := make([]manyMessage, manyFiller)
	for i := range all {
		day := (i - i/3) % manyDays
		if i%3 == 0 { // so about 170 more of them on each of these
			day = []int{20, 31, 45}[i/3%3]
		}
		colour, thing, place := colours[i%len(colours)], things[i%len(things)], where[i%len(where)]
		all[i] = manyMessage{
			id: fmt.Sprint("filler-", i), sender: []string{"busy", "other", "another", "busy"}[i%4], labelled: i%32 == 0,
			at:      manyStart.AddDate(0, 0, day).Add(time.Duration(i*53%1440) * time.Minute),
			subject: "The " + colour + " " + thing, text: "It is " + place + ", next to the " + colours[(i/7)%len(colours)] + " one.",
		}
	}
	return all
}

func (m manyMessage) store(ctx context.Context, client *typekit.Client) (typekit.Stored, error) {
	return client.Store(ctx, manyAccount, typekit.Message{
		Envelope: contract.Envelope{
			DedupeKey: manyKey + "-" + m.id, DeliveryID: "d1", Direction: contract.DirectionIn, SortAt: m.at,
			SenderVerified: contract.VerifiedUnknown, Title: m.subject,
			Participants: []contract.Participant{{Role: contract.RoleFrom, Address: contract.Address{
				Kind: madeup.AddressKind, Value: m.sender + "@madeup.example",
			}}},
		},
		Content: contract.Content{
			Display: contract.Display{Text: m.text}, Text: contract.Text{Subject: m.subject, Body: m.text, Full: m.text},
		},
		Files: []typekit.File{{ID: "raw", Role: contract.FileRaw, MediaType: "text/plain", Charset: "utf-8", Data: []byte(m.text)}},
	})
}

// manyTable is core's table in the environment that is tested. Only test's will do.
func manyTable(environment, kind string) (string, error) {
	if environment != manyEnvironment || kind == deploytest.Prod {
		return "", errors.New("this proof is only for the environment " + manyEnvironment)
	}
	return "jmail-core-" + manyEnvironment + "-main", nil
}

// inManyAccount writes the account as putMadeUpRows writes others, and makes the tests' login a member of it until the test ends.
func inManyAccount(t *testing.T) {
	t.Helper()
	table, err := manyTable(deploytest.Environment(t), deploytest.EnvironmentType(t))
	if err != nil {
		t.Fatal(err)
	}
	beMember(t) // so that the table has the login
	var app struct {
		ID string `json:"client_id"`
	}
	if err := json.Unmarshal([]byte(os.Getenv("RDK_API_PEOPLE_TEST_LOGIN_TESTER")), &app); err != nil || app.ID == "" { // as smoke.PeopleTester has it
		t.Fatal("the tests' login can't be read")
	}
	cfg, err := config.LoadDefaultConfig(t.Context())
	if err != nil {
		t.Fatal("the AWS settings can't be read")
	}
	client := dynamodb.NewFromConfig(cfg)
	t.Cleanup(func() { // t.Context() has ended by then
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), time.Minute)
		defer cancel()
		if err := leaveMany(ctx, client, table, app.ID); err != nil {
			t.Errorf("the tests' login is still a member of the proof's account, for up to %s: %v", manyMember, onlyCode(err))
		}
	})
	if err := joinMany(t.Context(), client, table, app.ID); err != nil {
		t.Fatalf("the proof's account can't be written: %v", onlyCode(err))
	}
}

func joinMany(ctx context.Context, client *dynamodb.Client, table, app string) error {
	members, err := manyMembership(ctx, client, table, app)
	if err != nil {
		return err
	}
	for _, row := range members {
		row[rows.TTL] = rows.Number(time.Now().Add(manyMember).Unix()) // rdk's check of who is a member goes by it
	}
	claim := addresses.Claim{Address: addresses.Address{Kind: madeup.AddressKind, Value: manyAddress}, Account: manyAccount}
	settings := rows.SettingsItem(manyAccount, rows.Settings{Name: "Search proof", Language: madeup.Language})
	return rows.PutAll(ctx, client, table, slices.Concat(members, claim.Items(), []rows.Item{settings}))
}

// leaveMany ends the membership, and leaves the account.
func leaveMany(ctx context.Context, client *dynamodb.Client, table, app string) error {
	members, err := manyMembership(ctx, client, table, app)
	if err != nil {
		return err
	}
	var writes []types.TransactWriteItem
	for _, row := range members {
		key := rows.Item{rows.PK: row[rows.PK], rows.SK: row[rows.SK]}
		writes = append(writes, types.TransactWriteItem{Delete: &types.Delete{TableName: &table, Key: key}})
	}
	_, err = client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: writes})
	return err
}

// manyMembership are the rows that a membership of the account adds to those that the made-up user and the login have.
func manyMembership(ctx context.Context, client *dynamodb.Client, table, app string) ([]rows.Item, error) {
	person, err := users.Find(ctx, client, table, madeup.User)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(person.Logins, func(l users.Login) bool { return l.Subject == app })
	if i < 0 {
		return nil, errors.New("the made-up user doesn't have the tests' login")
	}
	had := users.Items(person.Logins[i], person.User, madeup.Account)
	return slices.DeleteFunc(users.Items(person.Logins[i], person.User, manyAccount), func(row rows.Item) bool {
		return slices.ContainsFunc(had, func(h rows.Item) bool { return reflect.DeepEqual(h, row) })
	}), nil
}

// onlyCode leaves out what AWS says, which can have the AWS account and the role in it.
func onlyCode(err error) error {
	if e, ok := errors.AsType[smithy.APIError](err); ok {
		return errors.New("AWS answered " + e.ErrorCode())
	}
	return err
}

// labelInProof is the ID of the account's only label, which this makes if it isn't there.
func labelInProof(t *testing.T) string {
	t.Helper()
	reply := loggedIn(t).ListLabels(smoke.CoreListLabelsRequest{Acct: manyAccount})
	is(t, "list the labels", reply, http.StatusOK)
	var got struct{ Labels []label }
	reply.JSON(&got)
	for _, l := range got.Labels {
		if l.Name == manyLabel {
			return l.ID
		}
	}
	return labelIn(t, "make a label", createLabel(t, manyAccount, rand.Text(), manyLabel)).ID
}

// storeMany stores all the messages, and puts the label on some. The last that it stores says that all of that is done.
func storeMany(t *testing.T, label string) {
	t.Helper()
	done := manyMessage{id: "done", sender: "done", at: manyStart, subject: "Done", text: "All are here."}
	isDone := map[string]any{"filters": map[string]any{"from": []map[string]string{{"kind": madeup.AddressKind, "value": "done@madeup.example"}}}}
	if slices.Contains(searchIn(t, manyAccount, isDone).ids(), done.message()) {
		return
	}
	client := typekitClient(t)
	if err := client.Register(t.Context(), madeuptype.Manifest(madeuptype.Sample)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	all := append(manyFillers(), manyNeedles()...)
	threads := make([]string, len(all))
	until, cancel := context.WithCancel(t.Context())
	if end, ok := t.Deadline(); ok { // go kills the tests then, and nothing would tidy up
		until, cancel = context.WithDeadline(t.Context(), end.Add(-manyTidy))
	}
	defer cancel()
	group, ctx := errgroup.WithContext(until)
	group.SetLimit(manyAtOnce)
	for i, m := range all {
		group.Go(func() error {
			stored, err := m.store(ctx, client)
			if threads[i] = stored.ThreadID; err == nil && stored.MessageID != m.message() {
				err = fmt.Errorf("%s has another ID than it should", m.id)
			}
			return err
		})
	}
	if err := group.Wait(); err != nil {
		t.Fatalf("not all messages are stored. To run this again goes on: %v", onlyCode(err))
	}
	t.Logf("%d messages were stored in %s", len(all), time.Since(start).Round(time.Second))
	var changes []map[string]any
	for i, m := range all {
		if m.labelled {
			changes = append(changes, map[string]any{"id": threads[i], "putOn": []string{label}})
		}
	}
	is(t, "put the label on", modifyThreads(t, manyAccount, rand.Text(), changes...), http.StatusOK)
	// Only the needles have to be in the index, and they are stored last, so nearly all the others are by then.
	for start := time.Now(); ; time.Sleep(4 * time.Second) {
		missing := slices.DeleteFunc(manyNeedles(), func(m manyMessage) bool {
			body := map[string]any{"text": m.subject + " " + m.text, "filters": map[string]any{
				"since": m.at.Format(time.RFC3339), "before": m.at.Add(time.Second).Format(time.RFC3339),
			}}
			return slices.Contains(searchIn(t, manyAccount, body).ids(), m.message())
		})
		if len(missing) == 0 {
			break
		}
		if time.Since(start) > proofWait {
			t.Fatalf("%d messages aren't in the index", len(missing))
		}
	}
	if _, err := done.store(t.Context(), client); err != nil {
		t.Fatal(err)
	}
}

func TestCoreSearchAmongMany(t *testing.T) {
	if os.Getenv("SEARCH_PROOF") != "filters" {
		t.Skip("it runs only with SEARCH_PROOF=filters")
	}
	inManyAccount(t)
	label := labelInProof(t)
	storeMany(t, label)
	idOf := map[string]string{}
	for _, m := range manyNeedles() {
		idOf[m.id] = m.message()
	}
	ask := func(text string, filters map[string]any) searchResults {
		t.Helper()
		t.Logf("%s:", text)
		return searchIn(t, manyAccount, map[string]any{"text": text, "filters": filters})
	}
	inTop := func(got searchResults, id string) bool {
		ids := got.ids()
		return slices.Contains(ids[:min(len(ids), proofTop)], idOf[id])
	}
	since := manyStart.Format(time.RFC3339)

	// There are over 3,000 vectors, so a search by meaning looks at all back to some time, and says so. Going on from there
	// gets the rest.
	for id, text := range map[string]string{"oldest": askOldest, "middle": askMiddle, "newest": askNewest} {
		got := ask(text, map[string]any{"since": since})
		if got.CompleteBackTo == nil || got.Incomplete {
			t.Errorf("for all days, it doesn't say how far back it looked, or says incomplete: %v", got.Incomplete)
			continue
		}
		t.Logf("it looked at all back to %s", got.CompleteBackTo.Format(time.DateTime))
		if id == "oldest" && !inTop(got, id) {
			t.Log("one query for all that is older missed the oldest")
			got = ask(text, map[string]any{"since": since, "before": got.CompleteBackTo.Format(time.RFC3339)})
		}
		if !inTop(got, id) {
			t.Errorf("for all days, it doesn't find the %s", id)
		}
	}

	busy := []map[string]string{{"kind": madeup.AddressKind, "value": "busy@madeup.example"}}
	if got := ask(askSender, map[string]any{"from": busy}); !inTop(got, "sender") || got.CompleteBackTo != nil || got.Incomplete {
		t.Errorf("for a sender of many messages, it finds the message: %v, and says back to %v", inTop(got, "sender"), got.CompleteBackTo)
	}

	labelled := map[string]bool{}
	for _, m := range append(manyFillers(), manyNeedles()...) {
		labelled[m.message()] = m.labelled
	}
	for _, text := range []string{askLabelled, `"dentist"`} {
		got := ask(text, map[string]any{"labels": []string{label}})
		if ids := got.ids(); len(ids) == 0 || ids[0] != idOf["labelled"] || got.Incomplete || got.CompleteBackTo != nil {
			t.Errorf("%s: with the label, the message isn't first, or it says that something may be missing", text)
		}
		if slices.ContainsFunc(got.ids(), func(id string) bool { return !labelled[id] }) {
			t.Errorf("%s: it finds a message without the label", text)
		}
	}

	if got := ask(askMiddle, map[string]any{"places": []string{"inbox"}}); !inTop(got, "middle") || !got.Incomplete {
		t.Errorf("in a place with very many, it finds the message: %v, and says incomplete: %v", inTop(got, "middle"), got.Incomplete)
	}
	late := map[string]any{"places": []string{"inbox"}, "since": manyStart.AddDate(0, 0, 45).Format(time.RFC3339)} // over 400 messages
	if got := ask(askNewest, late); !inTop(got, "newest") || got.Incomplete {
		t.Errorf("there in the last days, it finds the message: %v, and says incomplete: %v", inTop(got, "newest"), got.Incomplete)
	}
}
