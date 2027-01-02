package intake

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit/committest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/files"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// world is an account in a made-up AWS.
type world struct {
	*testing.T
	aws    *awstest.AWS
	table  *dynamotest.Table
	bucket *awstest.Bucket
	intake *Intake
	heard  *committest.Heard
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{T: t, table: dynamotest.NewTable(t, dynamotest.Faults{}), bucket: awstest.NewBucket(), heard: &committest.Heard{}}
	w.aws = awstest.New(t, signedBy(t, "made-up", w.table), byUse(t, w.bucket))
	w.intake = intake(w.aws.Config())
	w.put(rows.SettingsItem("a1", rows.Settings{Language: "en"}))
	return w
}

// adding is the config with the credentials that may only add files.
func adding(config aws.Config) aws.Config {
	config.Credentials = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "adder", SecretAccessKey: "made-up"}, nil
	})
	return config
}

// signedBy fails the test if a request comes with other credentials.
func signedBy(t *testing.T, key string, next http.Handler) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed := r.Header.Get("Authorization") + " Credential=" + r.URL.Query().Get("X-Amz-Credential") // one for a link
		if !strings.Contains(signed, "Credential="+key+"/") {
			t.Errorf("a %s isn't signed by %s", r.Method, key)
		}
		next.ServeHTTP(w, r)
	})
}

// byUse wants the adder's credentials for what adds files, and the others for what lists and reads them. Every test
// that commits goes through it.
func byUse(t *testing.T, bucket http.Handler) http.Handler {
	t.Helper()
	read, add := signedBy(t, "made-up", bucket), signedBy(t, "adder", bucket)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			read.ServeHTTP(w, r)
		} else {
			add.ServeHTTP(w, r)
		}
	})
}

func (w *world) put(item rows.Item) {
	w.Helper()
	_, err := w.intake.dynamo.PutItem(w.Context(), &dynamodb.PutItemInput{TableName: aws.String("main"), Item: item})
	w.must(err)
}

func (w *world) must(err error) {
	w.Helper()
	if err != nil {
		w.Fatal(err)
	}
}

// rows gives all rows whose partition starts with this, after the account's prefix.
func (w *world) rows(start string) []rows.Item {
	w.Helper()
	reply, err := w.intake.dynamo.Scan(w.Context(), &dynamodb.ScanInput{TableName: aws.String("main")})
	w.must(err)
	var found []rows.Item
	for _, item := range reply.Items {
		if strings.HasPrefix(text(item[rows.PK]), "A#a1#"+start) {
			found = append(found, item)
		}
	}
	return found
}

// one gives the only such row.
func (w *world) one(start string) rows.Item {
	w.Helper()
	found := w.rows(start)
	if len(found) != 1 {
		w.Fatalf("there are %d rows of %s, not 1", len(found), start)
	}
	return found[0]
}

func zipped(t testing.TB, content string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if _, err := io.WriteString(z, content); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// madeUpType is what the type of the messages registered with. Prepare needs only its name.
var madeUpType = contract.Manifest{Type: "madeup", Audience: contract.AudienceAccount, Variables: []contract.Variable{
	{Key: "size", Kind: contract.KindNumber}, {Key: "list", Kind: contract.KindText},
	{Key: "scan", Kind: contract.KindChoice, Values: []string{"clean", "unsure", "unchecked"}}, {Key: "isUrgent", Kind: contract.KindYesNo},
}}

const goodContent = `{"contractVersion":1,"display":{"text":"Made up"},"text":{"body":"Made up","full":"Made up"}}`

// message is what a type has: the files and the envelope.
type message struct {
	envelope contract.Envelope
	files    []File
	data     map[string][]byte // by the ID of the file
}

func newMessage(t testing.TB) *message {
	t.Helper()
	m := &message{data: map[string][]byte{}, envelope: contract.Envelope{
		ContractVersion: 1, DedupeKey: "key", DeliveryID: "d1", Direction: contract.DirectionIn, SenderVerified: contract.VerifiedYes,
		SortAt: time.Date(2026, 12, 30, 0, 15, 0, 123456789, time.UTC), Title: "A title", Preview: "A preview",
		Participants: []contract.Participant{
			{Role: contract.RoleTo, Address: contract.Address{Kind: "madeup", Value: "me@madeup.example"}},
			{Role: contract.RoleFrom, Address: contract.Address{Kind: "madeup", Value: "someone@madeup.example"}, Name: "Someone"},
		},
		DeliveredTo: []string{"me@madeup.example"},
		Threading:   contract.Threading{Own: "k1"},
		Variables:   map[string]any{"suspect": false, "size": 1.5, "list": "a"},
	}}
	m.add("raw", contract.FileRaw, []byte("made up"))
	m.content(zipped(t, goodContent))
	return m
}

func (m *message) add(id string, role contract.FileRole, data []byte) {
	hash := sha256.Sum256(data)
	m.data[id] = data
	m.files = append(m.files, File{
		ID: id, Role: string(role), Size: int64(len(data)), SHA256: hex.EncodeToString(hash[:]), MediaType: "text/plain", Charset: "utf-8",
	})
	if role != contentRole {
		m.envelope.Files = append(m.envelope.Files, contract.File{ID: id, Role: role, Name: id + ".txt"})
	}
}

func (m *message) content(data []byte) {
	m.add("content", contentRole, data)
	m.envelope.Content = contract.ContentRef{File: "content", SHA256: m.files[len(m.files)-1].SHA256}
}

// upload does what a type does before it commits: prepares the message and uploads its files, less those that are left out.
func (w *world) upload(m *message, except ...string) {
	w.Helper()
	prepared, err := w.intake.Prepare(w.Context(), "madeup", m.envelope.DedupeKey, m.files)
	w.must(err)
	for _, u := range prepared.Uploads {
		if len(except) > 0 && u.ID == except[0] {
			continue
		}
		request, err := http.NewRequestWithContext(w.Context(), http.MethodPut, u.URL, bytes.NewReader(m.data[u.ID]))
		w.must(err)
		for name, value := range u.Headers {
			request.Header.Set(name, value)
		}
		reply, err := http.DefaultClient.Do(request)
		w.must(err)
		_ = reply.Body.Close()
		if reply.StatusCode != http.StatusOK && reply.StatusCode != http.StatusPreconditionFailed {
			w.Fatalf("the upload's status is %d", reply.StatusCode)
		}
	}
}

func (w *world) commit(m *message) Committed {
	w.Helper()
	got, err := w.intake.Commit(w.Context(), w.heard, madeUpType, m.envelope)
	w.must(err)
	if got.MessageID != MessageID("a1", "madeup", m.envelope.DedupeKey) || got.ThreadID == "" {
		w.Fatalf("the answer is %+v", got)
	}
	return got
}

// checkOne fails unless there is exactly one message, in one thread, that was logged once.
func (w *world) checkOne(got Committed) {
	w.Helper()
	m := w.one("M#")
	if text(m[rows.PK]) != "A#a1#M#"+got.MessageID || text(m[threadID]) != got.ThreadID {
		w.Error("the message's row isn't that of the message in the thread")
	}
	thread := w.rows("T#")
	if len(thread) != 2 {
		w.Fatalf("there are %d rows of threads, not a thread and one message in it", len(thread))
	}
	for _, item := range thread {
		if text(item[rows.PK]) != "A#a1#T#"+got.ThreadID {
			w.Error("there is a row of another thread")
		}
	}
	w.one("LOG")
	if len(w.rows("PREP")) != 0 {
		w.Error("the list of promised files is still there")
	}
	w.checkVectors(map[string]int64{"2026-12-30": 1})
}

func TestCommitStoresAMessage(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	w.upload(m)
	got := w.commit(m)
	w.checkOne(got)
	if len(got.ThreadID) != 26 || strings.ToLower(got.ThreadID) != got.ThreadID {
		t.Errorf("the thread's ID is %s", got.ThreadID)
	}

	row := w.one("M#")
	rev := text(row[rows.Rev])
	for _, item := range append(w.rows("T#"), w.one("LOG")) {
		if text(item[rows.Rev]) != rev && item["count"] != nil {
			t.Error("the thread has another rev")
		}
	}
	hash := func(id string) []byte {
		h := sha256.Sum256(m.data[id])
		return h[:]
	}
	envelopeName := text(row["envelope"])
	want := rows.Item{
		rows.PK: rows.Text("A#a1#M#" + got.MessageID), rows.SK: rows.Text("META"), rows.Rev: rows.Text(rev),
		"contractVersion": rows.Number(1), "dedupeKey": rows.Text("key"), "direction": rows.Text("in"),
		"sortAt": rows.Text("2026-12-30T00:15:00.123456789Z"), "senderVerified": rows.Text("yes"),
		"title": rows.Text("A title"), "preview": rows.Text("A preview"),
		"participants": listOf([]types.AttributeValue{
			mapValue(rows.Item{"role": rows.Text("from"), "name": rows.Text("Someone"), "address": mapValue(rows.Item{
				"kind": rows.Text("madeup"), "value": rows.Text("someone@madeup.example"),
			})}),
			mapValue(rows.Item{"role": rows.Text("to"), "address": mapValue(rows.Item{
				"kind": rows.Text("madeup"), "value": rows.Text("me@madeup.example"),
			})}),
		}),
		"participantCount": rows.Number(2), "deliveredTo": listOf(texts([]string{"me@madeup.example"})),
		"threading": mapValue(rows.Item{"own": rows.Text("k1")}),
		"variables": mapValue(rows.Item{
			"suspect": boolean(false), "list": rows.Text("a"), "size": &types.AttributeValueMemberN{Value: "1.5"},
		}),
		"type": rows.Text("madeup"), "audience": rows.Text("account"), "thread": rows.Text(got.ThreadID), "arrived": rows.Number(1),
		"threadBy": rows.Text("join"), "placeBy": rows.Text("core"),
		"deliveryIds": listOf(texts([]string{"d1"})), "envelope": rows.Text(envelopeName), "fileCount": rows.Number(1), "vectors": rows.Number(1),
		"files": listOf([]types.AttributeValue{mapValue(rows.Item{
			"id": rows.Text("raw"), "role": rows.Text("raw"), "name": rows.Text("raw.txt"), "size": rows.Number(7),
			"mediaType": rows.Text("text/plain"), "charset": rows.Text("utf-8"), "hash": &types.AttributeValueMemberB{Value: hash("raw")},
		})}),
		"content": mapValue(rows.Item{
			"id": rows.Text("content"), "role": rows.Text("content"), "size": rows.Number(int64(len(m.data["content"]))),
			"mediaType": rows.Text("text/plain"), "charset": rows.Text("utf-8"), "hash": &types.AttributeValueMemberB{Value: hash("content")},
		}),
	}
	same(t, "the message", row, want)

	for _, item := range w.rows("T#") {
		if text(item[rows.SK]) == "META" {
			same(t, "the thread", item, rows.Item{
				rows.PK: rows.Text("A#a1#T#" + got.ThreadID), rows.SK: rows.Text("META"), rows.Rev: rows.Text(rev), "contentRev": rows.Text(rev),
				"subject": rows.Text("A title"), "preview": rows.Text("A preview"), "unread": boolean(true), "count": rows.Number(1), "arrived": rows.Number(1),
				"unreadNumbers": listOf([]types.AttributeValue{rows.Number(1), rows.Number(1)}),
				"onlyFrom":      mapValue(rows.Item{"kind": rows.Text("madeup"), "value": rows.Text("someone@madeup.example")}),
				"first":         rows.Text("001798589700123#" + got.MessageID), "last": rows.Text("001798589700123#" + got.MessageID),
				"newestIn": mapValue(rows.Item{"last": rows.Text("001798589700123#" + got.MessageID)}),
				"lastIn":   rows.Text("001798589700123#" + got.MessageID), "lastAt": rows.Number(1798589700123), "types": mapValue(rows.Item{"madeup": rows.Number(1)}),
				"labels": mapValue(rows.Item{"inbox": mapValue(rows.Item{"by": rows.Text("core"), "at": rows.Number(now.UnixMilli())})}),
				"people": listOf([]types.AttributeValue{mapValue(rows.Item{
					"kind": rows.Text("madeup"), "value": rows.Text("someone@madeup.example"), "name": rows.Text("Someone"),
					"last": rows.Text("001798589700123#" + got.MessageID),
				})}),
			})
		} else if text(item[rows.SK]) != "M#001798589700123#"+got.MessageID {
			t.Errorf("the message is in the thread as %s", text(item[rows.SK]))
		} else if w.number(item["arrived"]).Int64() != 1 {
			t.Error("the message has another number there")
		}
	}

	w.checkLists(map[string]month{"inbox 2026-12": {1, 1}, "all 2026-12": {1, 1}, "unread 2026-12": {1, 1}})
	for _, item := range w.rows("L#") {
		same(t, "the row in a list", item, rows.Item{
			rows.PK: item[rows.PK], rows.SK: rows.Text("001798589700123#" + got.ThreadID), rows.Rev: rows.Text(rev),
		})
	}

	log := w.one("LOG")
	commitID := text(log[rows.SK])
	for _, name := range []string{rows.PK, rows.SK, rows.TTL, rows.Rev} {
		if log[name] == nil {
			t.Errorf("the log has no %s", name)
		}
		delete(log, name)
	}
	same(t, "the log", log, rows.Item{
		"account": rows.Text("a1"), "commit": rows.Text(commitID), "correlationId": rows.Text("d1"),
		"eventNames": listOf(texts([]string{"message.stored"})),
		"labels":     listOf(texts([]string{ownlabels.Starting[0].ID})), // as it is the account's first message
		"at":         rows.Number(now.UnixMilli()), "who": rows.Text("type#madeup"),
		"messages": listOf(texts([]string{got.MessageID})), "threads": listOf(texts([]string{got.ThreadID})),
		"events": listOf([]types.AttributeValue{mapValue(rows.Item{
			"name": rows.Text("message.stored"), "type": rows.Text("madeup"),
			"messageId": rows.Text(got.MessageID), "threadId": rows.Text(got.ThreadID),
		})}),
	})

	kept := w.bucket.Files()["mail/a1/"+got.MessageID+"/"+envelopeName]
	sum := sha256.Sum256(kept)
	if envelopeName != ".envelope-"+hex.EncodeToString(sum[:]) {
		t.Errorf("the stored envelope is %s", envelopeName)
	}
	var stored keptEnvelope
	w.must(json.Unmarshal(kept, &stored))
	if stored.Version != 1 || stored.Type != "madeup" || len(stored.Files) != 2 || File(stored.Files[0]) != m.files[0] ||
		fmt.Sprint(stored.Envelope) != fmt.Sprint(m.envelope) {
		t.Errorf("the stored envelope says %s", kept)
	}
}

func boolean(b bool) types.AttributeValue { return &types.AttributeValueMemberBOOL{Value: b} }

func same(t *testing.T, what string, got, want rows.Item) {
	t.Helper()
	g, err := json.Marshal(got, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	w, err := json.Marshal(want, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	if string(g) != string(w) {
		t.Errorf("%s is\n%s, not\n%s", what, g, w)
	}
}

func TestAMessageFromTheAccount(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	m.envelope.Direction = contract.DirectionOut
	w.upload(m)
	w.commit(m)
	for _, item := range w.rows("T#") {
		if text(item[rows.SK]) != "META" {
			continue
		}
		if item["unread"].(*types.AttributeValueMemberBOOL).Value {
			t.Error("the thread is unread")
		}
		if people := list(item["people"]); len(people) != 1 || text(people[0].(*types.AttributeValueMemberM).Value["value"]) != "me@madeup.example" {
			t.Error("the thread's people aren't those it was sent to")
		}
	}
	w.checkLists(map[string]month{"inbox 2026-12": {1, 0}, "all 2026-12": {1, 0}})
}

func TestTheSameDeliveryAgain(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	w.upload(m)
	first := w.commit(m)
	before, files := w.one("M#"), len(w.bucket.Files())
	if again := w.commit(m); again != first {
		t.Errorf("the answer is %+v, and was %+v", again, first)
	}
	w.checkOne(first)
	same(t, "the message", w.one("M#"), before)
	if len(w.bucket.Files()) != files {
		t.Error("a file was added")
	}
}

// The line has the two IDs that a message is followed by, and nothing of the account or the content.
func TestAStoredMessageIsLoggedOnce(t *testing.T) {
	w := newWorld(t)
	said := logged(t)
	m := newMessage(t)
	if _, err := w.intake.Commit(t.Context(), w.heard, madeUpType, m.envelope); !errors.Is(err, ErrPrepareAgain) || said.Len() != 0 {
		t.Fatalf("with no files, the error is %v and the log %s", err, said)
	}
	w.upload(m)
	got := w.commit(m)
	if _, line, _ := strings.Cut(said.String(), " "); line != // after the time
		"level=INFO msg=\"stored a message\" message="+got.MessageID+" correlation_id=d1\n" {
		t.Errorf("the log says %s", line)
	}

	said.Reset()
	w.commit(m)
	m.envelope.DeliveryID = "d2"
	w.commit(m)
	if said.Len() != 0 {
		t.Errorf("a message that was there already is logged: %s", said)
	}
}

func TestAnotherDelivery(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	w.upload(m)
	first := w.commit(m)
	rev := text(w.one("M#")[rows.Rev])
	for n := 2; n <= 23; n++ {
		m.envelope.DeliveryID = "d" + strconv.Itoa(n)
		m.envelope.DeliveredTo = []string{"other@madeup.example", "me@madeup.example"}
		if again := w.commit(m); again != first {
			t.Fatalf("the answer is %+v, and was %+v", again, first)
		}
	}
	row := w.one("M#")
	if got := list(row[deliveredTo]); len(got) != 2 || text(got[0]) != "me@madeup.example" || text(got[1]) != "other@madeup.example" {
		t.Error("the row doesn't have each address once, in order")
	}
	if ids := list(row[deliveryIDs]); len(ids) != 20 || text(ids[0]) != "d4" || text(ids[19]) != "d23" {
		t.Error("the row doesn't have the last 20 deliveries")
	}
	for _, item := range w.rows("T#") {
		if text(item[rows.SK]) != "META" {
			continue
		}
		if item[rows.Rev] == nil || text(item[rows.Rev]) == rev || text(item[rows.Rev]) != text(row[rows.Rev]) {
			t.Error("the thread hasn't the same new rev as the message")
		}
		if text(item["contentRev"]) != rev || item["count"].(*types.AttributeValueMemberN).Value != "1" {
			t.Error("the delivery counts as another message")
		}
	}
	w.checkLists(map[string]month{"inbox 2026-12": {1, 1}, "all 2026-12": {1, 1}, "unread 2026-12": {1, 1}})
	w.checkVectors(map[string]int64{"2026-12-30": 1})
	events := 0
	logs := w.rows("LOG")
	slices.SortFunc(logs, func(a, b rows.Item) int { return strings.Compare(text(a[rows.SK]), text(b[rows.SK])) })
	for n, log := range logs {
		if got := text(log["correlationId"]); got != "d"+strconv.Itoa(n+1) {
			t.Errorf("delivery %d has the correlation ID %s", n+1, got)
		}
		events += len(list(log["events"]))
	}
	if len(logs) != 23 || events != 1 {
		t.Errorf("there are %d rows of the log and %d events", len(logs), events)
	}
	envelopes := 0
	for name := range w.bucket.Files() {
		if strings.Contains(name, "/.envelope-") {
			envelopes++
		}
	}
	if envelopes != 23 {
		t.Errorf("%d envelopes are stored, not one for each delivery", envelopes)
	}
}

func TestTheFilesMustBeAsPromised(t *testing.T) {
	other := sha256.Sum256([]byte("another"))
	for name, change := range map[string]func(*world, *message){
		"never prepared":           func(*world, *message) {},
		"a file isn't uploaded":    func(w *world, m *message) { w.upload(m, "raw") },
		"no content.json uploaded": func(w *world, m *message) { w.upload(m, "content") },
		"a file that wasn't promised": func(w *world, m *message) {
			w.upload(m)
			m.envelope.Files = append(m.envelope.Files, contract.File{ID: "p1", Role: contract.FileAttachment})
		},
		"a file is left out": func(w *world, m *message) {
			w.upload(m)
			m.envelope.Files = nil
		},
		"another role": func(w *world, m *message) {
			w.upload(m)
			m.envelope.Files[0].Role = contract.FileBody
		},
		"another file as content.json": func(w *world, m *message) {
			w.upload(m)
			m.envelope.Files[0].ID, m.envelope.Content.File = "content", "raw"
		},
		"another content.json": func(w *world, m *message) {
			w.upload(m)
			m.envelope.Content.SHA256 = hex.EncodeToString(other[:])
		},
		"prepared again for other files": func(w *world, m *message) {
			w.upload(m)
			files := append([]File(nil), m.files...)
			files[0].SHA256 = hex.EncodeToString(other[:])
			_, err := w.intake.Prepare(w.Context(), "madeup", "key", files)
			w.must(err)
		},
		"prepared before rows had a rev": func(w *world, m *message) {
			w.upload(m)
			prep := w.one("PREP")
			delete(prep, rows.Rev)
			w.put(prep)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			m := newMessage(t)
			change(w, m)
			if _, err := w.intake.Commit(t.Context(), commit.Nobody, madeUpType, m.envelope); !errors.Is(err, ErrPrepareAgain) {
				t.Fatalf("the error is %v", err)
			}
			if len(w.rows("M#")) != 0 {
				t.Error("the message was stored")
			}
			// To start again puts it right.
			m = newMessage(t)
			w.upload(m)
			w.checkOne(w.commit(m))
		})
	}
}

// Between the check of the files and the transaction, another prepare may promise others, or the same again.
func TestPreparedAgainMeanwhile(t *testing.T) {
	for name, others := range map[string]bool{"other files": true, "the same files": false} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			m := newMessage(t)
			w.upload(m)
			w.aws.Fail(nil)
			w.commit(m)
			transaction := w.aws.Count() // which is the last request

			w = newWorld(t)
			w.upload(m)
			files := append([]File(nil), m.files...)
			if others {
				files[0].SHA256 = noHash
			}
			row, err := prepRow("a1", MessageID("a1", "madeup", "key"), now, files)
			w.must(err)
			rival := dynamodb.NewFromConfig(w.table.Config())
			w.aws.Fail(func(n int) awstest.Fault {
				if n == transaction {
					_, err = rival.PutItem(t.Context(), &dynamodb.PutItemInput{TableName: aws.String("main"), Item: row})
				}
				return awstest.None
			})
			got, commitErr := w.intake.Commit(t.Context(), commit.Nobody, madeUpType, m.envelope)
			w.must(err)
			if !others {
				w.must(commitErr)
				w.checkOne(got)
				return
			}
			if !errors.Is(commitErr, ErrPrepareAgain) || len(w.rows("M#")) != 0 {
				t.Errorf("the error is %v, and there are %d messages", commitErr, len(w.rows("M#")))
			}
		})
	}
}

func TestContentMustBeGood(t *testing.T) {
	big := `{"contractVersion":1,"display":{"text":"` + strings.Repeat("x", 1_000_000) + `"},"text":{"body":"","full":""}}`
	for name, data := range map[string][]byte{
		"not gzipped":         []byte(goodContent),
		"cut off":             zipped(t, goodContent)[:40],
		"not JSON":            zipped(t, "{"),
		"not as the contract": zipped(t, `{"contractVersion":1}`),
		"too big":             zipped(t, big),
		"too big, zipped":     bytes.Repeat([]byte("x"), files.MaxZipped+1),
		"empty":               {},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			m := newMessage(t)
			m.files, m.envelope.Files = nil, nil
			m.add("raw", contract.FileRaw, []byte("made up"))
			m.content(data)
			w.upload(m)
			_, err := w.intake.Commit(t.Context(), commit.Nobody, madeUpType, m.envelope)
			var invalid *InvalidError
			if !errors.As(err, &invalid) || invalid.Path != "/content" {
				t.Errorf("the error is %v", err)
			}
			if len(w.rows("M#")) != 0 {
				t.Error("the message was stored")
			}
		})
	}
}

func TestWhatCanNeverBeStored(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*contract.Envelope)
		path   string
	}{
		"before 1970":           {func(e *contract.Envelope) { e.SortAt = time.Unix(0, -1) }, "/sortAt"},
		"a number too big":      {func(e *contract.Envelope) { e.Variables["n"] = -1e126 }, "/variables"},
		"a number too small":    {func(e *contract.Envelope) { e.Variables["n"] = 1e-131 }, "/variables"},
		"the first moment":      {func(e *contract.Envelope) { e.SortAt = time.Unix(0, 0).UTC() }, ""},
		"the biggest number":    {func(e *contract.Envelope) { e.Variables["n"] = 1e125 }, ""},
		"0, which is no number": {func(e *contract.Envelope) { e.Variables["n"] = 0.0 }, ""},
	} {
		m := newMessage(t)
		tc.change(&m.envelope)
		err := storable(m.envelope)
		var invalid *InvalidError
		if errors.As(err, &invalid) != (tc.path != "") || tc.path != "" && invalid.Path != tc.path {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
}

// S3 answers so while an upload of the same name is under way.
func TestTheEnvelopeIsBeingStored(t *testing.T) {
	for name, tc := range map[string]struct {
		times int
		fails bool
	}{"for a moment": {2, false}, "for too long": {100, true}} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			m := newMessage(t)
			w.upload(m)
			refused := 0
			busy := http.HandlerFunc(func(reply http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut && refused < tc.times {
					refused++
					reply.WriteHeader(http.StatusConflict)
					_, _ = io.WriteString(reply, "<Error><Code>ConditionalRequestConflict</Code></Error>")
					return
				}
				w.bucket.ServeHTTP(reply, r)
			})
			config := awstest.New(t, w.table, busy).Config()
			got, err := intake(config).Commit(t.Context(), commit.Nobody, madeUpType, m.envelope)
			if tc.fails {
				if err == nil || len(w.rows("M#")) != 0 {
					t.Errorf("the error is %v, and there are %d messages", err, len(w.rows("M#")))
				}
				return
			}
			w.must(err)
			w.checkOne(got)
		})
	}
}

func TestCommitForNoAccount(t *testing.T) {
	w := newWorld(t)
	i := New(w.aws.Config(), adding(w.aws.Config()), "main", "files", "a2")
	if _, err := i.Commit(t.Context(), commit.Nobody, madeUpType, newMessage(t).envelope); !errors.Is(err, ErrNoAccount) {
		t.Errorf("the error is %v", err)
	}
}

// The done-when of the step: whatever call to AWS a commit dies at, before it or after it, a retry leaves one message.
func TestKilledAtEveryStep(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	w.upload(m)
	w.aws.Fail(nil)
	w.commit(m)
	total := w.aws.Count()
	if total < 8 {
		t.Fatalf("a commit makes only %d requests, so the test isn't testing it", total)
	}
	died := 0
	for _, fault := range []awstest.Fault{awstest.Before, awstest.After} {
		for step := 1; step <= total; step++ {
			t.Run(fmt.Sprintf("fault %d at request %d", fault, step), func(t *testing.T) {
				w := newWorld(t)
				m := newMessage(t)
				w.upload(m)
				w.aws.Fail(func(n int) awstest.Fault {
					if n == step {
						return fault
					}
					return awstest.None
				})
				_, err := w.intake.Commit(t.Context(), commit.Nobody, madeUpType, m.envelope)
				if errors.Is(err, ErrPrepareAgain) {
					t.Fatal("a broken connection was taken for a missing file")
				}
				if err != nil {
					died++
				} else if step != 3 && step != 4 { // the two that only read from S3, which Go's HTTP client may repeat by itself
					t.Fatal("there was no error")
				}
				if err != nil && (strings.Contains(err.Error(), "raw-") || strings.Contains(err.Error(), "content-")) {
					t.Error("the error has the name of a file")
				}
				w.aws.Fail(nil)
				w.checkOne(w.commit(m))
				// The type may start from the beginning, too.
				w.upload(m)
				w.checkOne(w.commit(m))
			})
		}
	}
	if died < 2*(total-2) {
		t.Errorf("only %d commits died", died)
	}
}

func TestManyAtOnce(t *testing.T) {
	for name, deliveries := range map[string]int{"the same delivery": 1, "different deliveries": 8} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.upload(newMessage(t))
			said := logged(t)
			const each = 16
			got := make([]Committed, each)
			errs := make([]error, each)
			var group sync.WaitGroup
			for n := range each {
				m := newMessage(t)
				m.envelope.DeliveryID = "d" + strconv.Itoa(n%deliveries)
				m.envelope.DeliveredTo = []string{strconv.Itoa(n%deliveries) + "@madeup.example"}
				group.Go(func() {
					i := New(w.aws.Config(), adding(w.aws.Config()), "main", "files", "a1")
					for range 20 { // as the type would, after losing to the others every time
						if got[n], errs[n] = i.Commit(t.Context(), commit.Nobody, madeUpType, m.envelope); errs[n] == nil || errors.Is(errs[n], ErrPrepareAgain) {
							return
						}
					}
				})
			}
			group.Wait()
			for n := range each {
				if errs[n] != nil || got[n] != got[0] {
					t.Fatalf("one got %+v and %v, and another %+v", got[n], errs[n], got[0])
				}
			}
			row := w.one("M#")
			if len(list(row[deliveryIDs])) != deliveries || len(list(row[deliveredTo])) != deliveries {
				t.Error("the row doesn't have each delivery once")
			}
			if logs := len(w.rows("LOG")); logs != deliveries {
				t.Errorf("there are %d rows of the log", logs)
			}
			if len(w.rows("T#")) != 2 {
				t.Error("there isn't one thread with one message")
			}
			w.checkVectors(map[string]int64{"2026-12-30": 1})
			if lines := strings.Count(said.String(), "stored a message"); lines != 1 {
				t.Errorf("the log says %d times that it was stored", lines)
			}
		})
	}
}

// Every list and text as long as the contract allows, in letters of 4 bytes, though an envelope of 1 MB can't have all of it.
func TestTheBiggestMessageFits(t *testing.T) {
	long := func(n int) string { return strings.Repeat("😀", n) }
	m := newMessage(t)
	e := &m.envelope
	e.Title, e.Preview, e.DedupeKey, e.DeliveryID = long(1000), long(500), long(512), long(256)
	e.Threading = contract.Threading{Own: long(1000), Weak: &contract.Weak{Key: long(1000), WithinDays: 30}}
	for range 10 {
		e.Threading.Joins = append(e.Threading.Joins, long(1000))
	}
	e.About = &contract.About{Key: long(1000), Name: long(500), State: contract.StateBad, Says: long(200), Link: "https://" + strings.Repeat("x", 2040)}
	e.Hints.Canary = long(200)
	for n := range 20 {
		e.Variables[fmt.Sprintf("v%063d", n)] = long(500)
	}
	from := contract.Participant{Role: contract.RoleFrom, Address: contract.Address{Kind: strings.Repeat("k", 32), Value: long(1000)}, Name: long(500)}
	for range 127 {
		from.Domains = append(from.Domains, long(253))
	}
	to := from
	to.Role, to.Domains = contract.RoleTo, nil
	e.Participants = nil
	for range 999 {
		e.Participants = append(e.Participants, to)
	}
	e.Participants = append(e.Participants, from)
	e.DeliveredTo = nil
	for n := range 100 {
		e.DeliveredTo = append(e.DeliveredTo, fmt.Sprintf("%03d", n)+long(997))
	}
	m.files, e.Files = nil, nil
	for n := range 1000 {
		id := fmt.Sprintf("%064d", n)
		m.files = append(m.files, File{ID: id, Role: "attachment", Size: 5 << 30, SHA256: hash, MediaType: strings.Repeat("m", 127), Charset: strings.Repeat("c", 40)})
		e.Files = append(e.Files, contract.File{ID: id, Role: contract.FileAttachment, Name: long(500)})
	}
	m.content([]byte("made up"))

	d := delivery{Intake: New(aws.Config{}, aws.Config{}, "main", "files", "a1"), kind: strings.Repeat("t", 64), audience: contract.AudienceParticipants, message: strings.Repeat("m", 26), envelope: *e, files: m.files}
	d.kept = envelopeFile + hash
	row, err := d.messageRow(strings.Repeat("t", 26))
	if err != nil {
		t.Fatal(err)
	}
	for n := range 19 {
		row[deliveryIDs] = listOf(append(list(row[deliveryIDs]), rows.Text(strconv.Itoa(n)+long(255))))
	}
	row["senderKind"] = rows.Text(string(contract.SenderOrganisation)) // the longest, by a rule
	thread := lists.Move(rows.ThreadKey("a1", "t1"), "inbox", lists.ByCore, 1)
	for n := range maxPeople { // each has written once
		d.envelope.Participants = []contract.Participant{from}
		d.envelope.Participants[0].Address.Value = strconv.Itoa(n) + long(999)
		d.addTo(thread, "rev", 1, false)
	}
	d.sentBy(thread, row)
	t.Logf("the message's row has %d bytes, and the thread's %d", rows.Size(row), rows.Size(thread))
	if rows.Size(row) > rows.MaxSize-20_000 || rows.Size(thread) > rows.MaxSize/4 {
		t.Error("a row is too near the most that DynamoDB takes")
	}
	first := list(row["participants"])
	if len(first) == 0 || text(first[0].(*types.AttributeValueMemberM).Value["role"]) != "from" {
		t.Error("the sender was cut")
	}
	if row["participantCount"].(*types.AttributeValueMemberN).Value != "1000" || row["fileCount"].(*types.AttributeValueMemberN).Value != "1000" {
		t.Error("the row doesn't say how many there are")
	}
	if row[deliveredToCut] == nil {
		t.Error("the row doesn't say that some addresses were cut")
	}
	if len(list(row["files"])) == 0 || len(list(row[deliveredTo])) == 0 {
		t.Error("a list was cut to nothing")
	}
}

func TestARowHasTheFirst100(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	m.files, m.envelope.Files = nil, nil
	for n := range 101 {
		m.add("f"+strconv.Itoa(n), contract.FileAttachment, []byte("made up"))
	}
	m.content(zipped(t, goodContent))
	w.upload(m)
	w.commit(m)
	row := w.one("M#")
	if n := len(list(row["files"])); n != 100 || row["fileCount"].(*types.AttributeValueMemberN).Value != "101" || row[deliveredToCut] != nil {
		t.Errorf("the row has %d files", n)
	}
}
