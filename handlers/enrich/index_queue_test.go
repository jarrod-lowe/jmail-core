package enrich

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/titantest"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/enrich/limits"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/queue"
)

const (
	indexes = "made-up-vectors"
	stored  = `{"account":"a1","commit":"c1","correlationId":"d1","events":[{"name":"message.stored","messageId":%q}]}`
)

// world is an AWS with the account a1, whose two limits in rdk/enrich.yaml are as AWS would have them: anything else is
// refused.
type world struct {
	*threadstest.World
	t       *testing.T
	written int // how many notes were saved or changed
	vectors *vectortest.Vectors
	titan   *titantest.Titan
	own     aws.Config // the limit one-account
	rest    aws.Config // the limit messages
}

func (w *world) OneAccount(context.Context) (aws.Config, error) { return w.own, nil }
func (w *world) Messages(context.Context) (aws.Config, error)   { return w.rest, nil }

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{World: threadstest.New(t, "a1"), t: t, vectors: vectortest.New(t), titan: titantest.New(t)}
	w.vectors.Refuse = func(r vectortest.Request) string {
		if !strings.HasPrefix(r.Index(), "a1-") || r.Body["vectorBucketName"] != indexes {
			return "AccessDeniedException"
		}
		return ""
	}
	none := http.NotFoundHandler()
	w.own = awstest.New(t, w.only("A#a1#STATE", "GetItem"), none).WithVectors(w.vectors).Config()
	files := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/"+threadstest.Bucket+"/mail/a1/") {
			t.Errorf("it may not %s %s", r.Method, r.URL.Path)
		}
		w.Files.ServeHTTP(rw, r)
	})
	w.rest = awstest.New(t, w.only("A#a1#M#", "GetItem", "BatchGetItem", "PutItem"), files).WithModels(w.titan).Config()
	return w
}

var partition = regexp.MustCompile(`"PK":\{"S":"([^"]*)"\}`)

// only is the table for credentials that reach the partitions that start with this. A message's own row can't be told apart
// from what says that it is indexed by AWS, so this does that.
func (w *world) only(start string, operations ...string) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.t.Error(err)
		}
		_, operation, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
		keys := partition.FindAllSubmatch(body, -1)
		if !slices.Contains(operations, operation) || len(keys) == 0 ||
			slices.ContainsFunc(keys, func(key [][]byte) bool { return !strings.HasPrefix(string(key[1]), start) }) {
			w.t.Errorf("it may not %s %s", operation, keys)
		}
		if operation == "PutItem" && !bytes.Contains(body, []byte(`"SK":{"S":"INDEX"}`)) {
			w.t.Error("it writes another row than INDEX")
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		w.Rows.ServeHTTP(rw, r)
	})
}

// says stores a message that says this.
func (w *world) says(subject, text string, change func(*contract.Envelope, *[]intake.File)) string {
	w.t.Helper()
	return w.Store(contract.Content{Text: contract.Text{Subject: subject, Body: text, Full: text + "\n> quoted"}}, change).MessageID
}

// mark is the row that says that a message is indexed, or nil.
func (w *world) mark(message string) rows.Item {
	w.t.Helper()
	reply, err := dynamodb.NewFromConfig(w.Config).GetItem(w.t.Context(), &dynamodb.GetItemInput{
		TableName: aws.String(threadstest.Table), Key: rows.IndexedKey("a1", message), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return reply.Item
}

func setNames(t *testing.T) {
	t.Helper()
	for name, value := range map[string]string{
		"MAIN_TABLE_NAME": threadstest.Table, "FILES_BUCKET_NAME": threadstest.Bucket, "SEARCH_VECTOR_BUCKET_NAME": indexes,
		"EMBED_PROFILE_ARN": titantest.Model, "EMBED_REGION": "ap-southeast-2",
	} {
		t.Setenv(name, value)
	}
}

// index gives the function a message with this body, and what it logged. Nothing that it says may have any of "secret" in it.
func index(t *testing.T, caller limits.Limits, body string) (lines []map[string]any, err error) {
	t.Helper()
	return indexTry(t, caller, body, 1)
}

// indexTry is index, for a message that comes this often with that.
func indexTry(t *testing.T, caller limits.Limits, body string, try int) (lines []map[string]any, err error) {
	t.Helper()
	setNames(t)
	var happened Happened
	if err := json.Unmarshal([]byte(body), &happened); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	defer slog.SetDefault(was)
	handler, err := New(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = handler.Index(t.Context(), queue.Message[Happened]{Body: happened, Try: try}, caller)
	said := strings.ToLower(log.String())
	if err != nil {
		said += strings.ToLower(err.Error())
	}
	if strings.Contains(said, "secret") || strings.Contains(said, `"a1"`) {
		t.Errorf("it gives away what it shouldn't: %s", said)
	}
	for line := range strings.Lines(log.String()) {
		var said map[string]any
		if err := json.Unmarshal([]byte(line), &said); err != nil {
			t.Fatal(err)
		}
		delete(said, "time")
		delete(said, "level")
		lines = append(lines, said)
	}
	return lines, err
}

func TestNewNeedsItsNames(t *testing.T) {
	setNames(t)
	if _, err := New(t.Context()); err != nil {
		t.Error(err)
	}
	for _, missing := range []string{
		"MAIN_TABLE_NAME", "FILES_BUCKET_NAME", "SEARCH_VECTOR_BUCKET_NAME", "EMBED_PROFILE_ARN", "EMBED_REGION",
	} {
		setNames(t)
		t.Setenv(missing, "")
		if _, err := New(t.Context()); err == nil {
			t.Errorf("there is no error without %s", missing)
		}
	}
}

func TestAStoredMessageIsIndexed(t *testing.T) {
	w := newWorld(t)
	w.Put(rows.SettingsItem("a1", rows.Settings{Name: "Secret", Language: "de"}))
	message := w.says("Secret plan", "Secret Budget.xlsx", func(e *contract.Envelope, _ *[]intake.File) {
		e.Participants = []contract.Participant{{Role: contract.RoleFrom, Name: "Secret Sam", Address: contract.Address{Kind: "madeup", Value: "secret"}}}
		for i := range 150 { // more than the message's row has
			e.Participants = append(e.Participants, contract.Participant{
				Role: contract.RoleTo, Address: contract.Address{Kind: "madeup", Value: fmt.Sprint("secret", i)},
			})
		}
	})
	lines, err := index(t, w, `{"account":"a1","commit":"c1","correlationId":"d1","events":[
		{"name":"thread.contentChanged","threadId":"t1"},
		{"name":"message.stored","type":"madeup","messageId":"`+message+`","threadId":"t1"}]}`)
	texts := w.titan.Texts()
	tokens := 0
	for _, text := range texts {
		tokens += len(text)
	}
	want := []map[string]any{
		{"msg": "an account has its search index now"},
		{"msg": "indexed a message", "message": message, "correlation_id": "d1", "vectors": 2.0, "tokens": float64(tokens)},
	}
	if err != nil || !reflect.DeepEqual(lines, want) {
		t.Errorf("it logged %v, with the error %v", lines, err)
	}
	found := w.vectors.Stored("a1-v1")
	if len(found) != 2 || len(texts) != 2 {
		t.Fatalf("there are %d vectors, of %d texts", len(found), len(texts))
	}
	slices.Sort(texts) // "Secret plan", and then "Subject: …"
	if texts[0] != "Secret plan" || !strings.HasSuffix(texts[1], "\n\nSecret Budget.xlsx") {
		t.Errorf("the texts are %q", texts)
	}
	for key, text := range map[string]string{message + "#subject": texts[0], message + "#0": texts[1]} {
		if !reflect.DeepEqual(found[key].Data, titantest.Vector(text)) {
			t.Errorf("%s has the vector of another text", key)
		}
	}
	first := found[message+"#0"].Metadata
	if to, _ := first["to"].([]any); len(to) != 150 {
		t.Errorf("it has %d recipients", len(to))
	}
	if first["body"] != "Secret Budget.xlsx\n> quoted" || first["type"] != "madeup" || first["date"] != float64(threadstest.At.Unix()) {
		t.Errorf("the index has %v", first)
	}
	for _, r := range w.vectors.Requests() { // the index is for the account's own language, which its settings say
		if sent, _ := json.Marshal(r.Body); r.Operation == "CreateIndex" && !strings.Contains(string(sent), `"language":"de"`) {
			t.Errorf("it asked for %s", sent)
		}
	}
	if mark := w.mark(message); !reflect.DeepEqual(mark["index"], rows.Text("v1")) || !reflect.DeepEqual(mark["vectors"], rows.Number(2)) || mark["at"] == nil {
		t.Errorf("the mark is %v", mark)
	}
}

// Each text that Titan gets costs money.
func TestTheSameEventAgainCostsNothing(t *testing.T) {
	w := newWorld(t)
	message := w.says("a", "b", nil)
	event := fmt.Sprintf(stored, message)
	if _, err := index(t, w, event); err != nil {
		t.Fatal(err)
	}
	asked, put := len(w.titan.Texts()), w.vectors.Asked("PutVectors")
	lines, err := index(t, w, event)
	if err != nil || len(lines) != 1 || lines[0]["msg"] != "a message is indexed already" || lines[0]["message"] != message {
		t.Errorf("it logged %v, with the error %v", lines, err)
	}
	if len(w.titan.Texts()) != asked || w.vectors.Asked("PutVectors") != put {
		t.Error("it did it all again")
	}
}

// Also if another message made the new index meanwhile.
func TestAMarkIsOnlyForTheIndexThatTheMessageIsIn(t *testing.T) {
	w := newWorld(t)
	one, two := w.says("a", "b", nil), w.says("c", "d", nil)
	for _, message := range []string{one, two} {
		if _, err := index(t, w, fmt.Sprintf(stored, message)); err != nil {
			t.Fatal(err)
		}
	}
	w.vectors.Delete("a1-v1")
	for _, message := range []string{one, two} {
		if _, err := index(t, w, fmt.Sprintf(stored, message)); err != nil {
			t.Fatal(err)
		}
		if _, there := w.vectors.Stored("a1-v1")[message+"#0"]; !there {
			t.Error("a message isn't in the new index")
		}
	}
}

func TestAnEventForOthers(t *testing.T) {
	w := newWorld(t)
	lines, err := index(t, w, `{"account":"a1","commit":"c1","events":[{"name":"thread.contentChanged"}]}`)
	if err != nil || lines != nil || len(w.vectors.Requests()) != 0 {
		t.Errorf("it logged %v, with the error %v", lines, err)
	}
}

// As after a reset, when its event was still waiting.
func TestAMessageThatIsGone(t *testing.T) {
	w := newWorld(t)
	lines, err := index(t, w, fmt.Sprintf(stored, "m1"))
	if err != nil || len(lines) != 2 || lines[1]["msg"] != "a message to index is gone" || len(w.titan.Texts()) != 0 || w.mark("m1") != nil {
		t.Errorf("it logged %v, with the error %v", lines, err)
	}
}

// Else a message would be taken as done, though it could never be found.
func TestAMessageThatIsNotIndexedFails(t *testing.T) {
	for name, fail := range map[string]func(*world, string){
		"a bad index":   func(w *world, _ string) { w.vectors.Mode = "CLASSIC" },
		"no vectors":    func(w *world, _ string) { w.titan.Refuse = func(string) string { return "ThrottlingException" } },
		"not stored":    func(w *world, _ string) { refuseToStore(w) },
		"no settings":   func(w *world, _ string) { w.Remove(rows.SettingsKey("a1")) },
		"no content":    func(w *world, _ string) { w.remove("/content-") },
		"no envelope":   func(w *world, _ string) { w.remove("/.envelope-") },
		"a broken line": func(w *world, _ string) { w.rest = broken(w.t) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			message := w.says("secret", "secret", nil)
			fail(w, message)
			lines, err := index(t, w, fmt.Sprintf(stored, message))
			if err == nil {
				t.Errorf("there is no error, and it logged %v", lines)
			}
			if w.mark(message) != nil {
				t.Error("it is marked as indexed")
			}
		})
	}
}

func refuseToStore(w *world) {
	before := w.vectors.Refuse
	w.vectors.Refuse = func(r vectortest.Request) string {
		if r.Operation == "PutVectors" {
			return "AccessDeniedException"
		}
		return before(r)
	}
}

func (w *world) remove(part string) {
	for name := range w.Files.Files() {
		if strings.Contains(name, part) {
			w.Files.Remove(name)
		}
	}
}

// broken is an AWS that refuses everything, with more in its answer than may be logged.
func broken(t *testing.T) aws.Config {
	refuse := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"__type":"com.amazon.coral.service#AccessDeniedException","Message":"secret"}`)
	})
	return awstest.New(t, refuse, refuse).Config()
}

// Trying again won't help, so it ends in the queue of messages that are set aside, with an alarm.
func TestIndexRefusesABodyItCantUse(t *testing.T) {
	const stored = `"events":[{"name":"message.stored","messageId":"m1"}]`
	for name, body := range map[string]string{
		"nothing":       `{}`,
		"no account":    `{"commit":"secret",` + stored + `}`,
		"no commit":     `{"account":"secret",` + stored + `}`,
		"no message ID": `{"account":"secret","commit":"secret","events":[{"name":"message.stored"}]}`,
	} {
		if lines, err := index(t, newWorld(t), body); err == nil || lines != nil {
			t.Errorf("%s: it logged %v, with the error %v", name, lines, err)
		}
	}
}

// The three parts that make an event are in three places: what a commit writes, the definition in rdk/main.yaml, and the
// type of the function that gets it. rdk checks none of them against another.
func TestAStoredMessageGivesOneEvent(t *testing.T) {
	w := newWorld(t)
	stored := w.Store(contract.Content{Text: contract.Text{Body: "secret"}}, nil)
	// Another change of the account, which gives no event.
	if err := commit.New(dynamodb.NewFromConfig(w.Config), threadstest.Table, "a1", commit.Nobody).
		Do(t.Context(), func(_ context.Context, tx *commit.Tx) error { tx.Log(nil); return nil }); err != nil {
		t.Fatal(err)
	}
	reply, err := dynamodb.NewFromConfig(w.Config).Scan(t.Context(), &dynamodb.ScanInput{TableName: aws.String(threadstest.Table)})
	if err != nil {
		t.Fatal(err)
	}
	definition := defined(t, "message-stored")
	var events []string
	for _, item := range reply.Items {
		if row := plain(item); definition.wants(t, row) {
			events = append(events, definition.write(t, row))
		}
	}
	if len(events) != 1 {
		t.Fatalf("%d of the %d rows give an event", len(events), len(reply.Items))
	}
	if strings.Contains(events[0], "secret") || strings.Contains(events[0], "Made up") {
		t.Error("the event has some of the content")
	}
	var happened Happened
	decoder := json.NewDecoder(strings.NewReader(events[0]))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&happened); err != nil {
		t.Fatal(err)
	}
	want := Event{Name: "message.stored", Type: "madeup", MessageID: stored.MessageID, ThreadID: stored.ThreadID}
	if happened.Account != "a1" || happened.Commit == "" || happened.CorrelationID != "d1" || !slices.Equal(happened.Events, []Event{want}) {
		t.Errorf("the event is %+v", happened)
	}
	if lines, err := index(t, w, events[0]); err != nil || len(lines) != 2 || lines[1]["message"] != stored.MessageID {
		t.Errorf("the function logs %v, with the error %v", lines, err)
	}
}

// writes saves a note of u1's in the account, or makes one say something else.
func (w *world) writes(subject, text string, was *intake.Committed) intake.Committed {
	w.t.Helper()
	w.written++
	in := intake.New(w.Config, w.Config, threadstest.Table, threadstest.Bucket, "a1")
	writing := intake.Writing{Key: fmt.Sprint("writes", w.written), User: "u1", Subject: subject, Text: text}
	var got intake.Committed
	var err error
	if was == nil {
		got, err = in.Save(w.t.Context(), commit.Nobody, madeuptype.Manifest(madeuptype.Note), writing)
	} else {
		got, err = in.Change(w.t.Context(), commit.Nobody, intake.Changing{Writing: writing, Message: was.MessageID, From: was.Version})
	}
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

// has is what the index has of a message: the body of the vector with the text, and the keys of them all.
func (w *world) has(message string) (body string, chunks []string) {
	for key, vector := range w.vectors.Stored("a1-v1") {
		if chunk, ok := strings.CutPrefix(key, message+"#"); ok {
			chunks = append(chunks, chunk)
			if chunk == "0" {
				body, _ = vector.Metadata["body"].(string)
			}
		}
	}
	slices.Sort(chunks)
	return body, chunks
}

const changed = `{"account":"a1","commit":"c2","correlationId":"d1","events":[{"name":"message.changed","messageId":%q}]}`

// The index has what the message says now, and nothing of what it said.
func TestAChangedMessageIsIndexedAgain(t *testing.T) {
	w := newWorld(t)
	long := strings.TrimSpace(strings.Repeat(strings.Repeat("Made up ", 400)+"\n\n", 3))
	note := w.writes("A subject", long, nil)
	check := func(what, event, want string, keys ...string) {
		t.Helper()
		if _, err := index(t, w, fmt.Sprintf(event, note.MessageID)); err != nil {
			t.Fatal(err)
		}
		if body, has := w.has(note.MessageID); body != want || !slices.Equal(has, keys) {
			t.Errorf("%s: the index has %.20q in %q", what, body, has)
		}
	}
	check("new", stored, long, "0", "1", "2", "subject")
	if w.vectors.Asked("DeleteVectors") != 0 {
		t.Error("it removes vectors of a message that was never changed")
	}
	note = w.writes("", "short", &note)
	check("changed", changed, "short", "0")
	asked := len(w.titan.Texts())
	check("the same event again", changed, "short", "0")
	check("the event of the saving, late", stored, "short", "0")
	if len(w.titan.Texts()) != asked {
		t.Error("it paid for the same text twice")
	}
	if mark := w.mark(note.MessageID); mark["envelope"] == nil || mark["content"] != nil {
		t.Errorf("the mark is %v", mark)
	}
	note = w.writes("Another", "other", &note)
	check("with a subject again", changed, "other", "0", "subject")
}

// A mark from before there were versions in them.
func TestAMarkWithoutAVersion(t *testing.T) {
	w := newWorld(t)
	note := w.writes("", "one", nil)
	for _, message := range []string{note.MessageID, w.says("a", "b", nil)} {
		if _, err := index(t, w, fmt.Sprintf(stored, message)); err != nil {
			t.Fatal(err)
		}
		mark := w.mark(message)
		delete(mark, "envelope")
		w.Put(mark)
		if lines, err := index(t, w, fmt.Sprintf(stored, message)); err != nil || len(lines) != 1 || lines[0]["msg"] != "a message is indexed already" {
			t.Errorf("it logged %v, with the error %v", lines, err)
		}
	}
	w.writes("", "two", &note)
	if _, err := index(t, w, fmt.Sprintf(changed, note.MessageID)); err != nil {
		t.Fatal(err)
	}
	if body, _ := w.has(note.MessageID); body != "two" {
		t.Errorf("the index has %q", body)
	}
}

// Whoever is slower leaves the text as it is now, also if the faster one has marked the message before or after.
func TestAMessageThatChangesWhileItIsIndexed(t *testing.T) {
	for name, at := range map[string]string{"before it stores the old text": "PutVectors", "after that": "DeleteVectors"} {
		for _, other := range []bool{false, true} { // whether another indexes the new version meanwhile
			t.Run(fmt.Sprintf("%s, %t", name, other), func(t *testing.T) {
				w := newWorld(t)
				note := w.writes("", "one", nil)
				note = w.writes("", "two", &note)
				done := false
				w.vectors.Before = func(r vectortest.Request) {
					if r.Operation != at || done {
						return
					}
					done = true
					w.writes("", "three", &note)
					if other {
						if _, err := index(t, w, fmt.Sprintf(changed, note.MessageID)); err != nil {
							t.Error(err)
						}
					}
				}
				if _, err := index(t, w, fmt.Sprintf(changed, note.MessageID)); err != nil {
					t.Fatal(err)
				}
				if body, keys := w.has(note.MessageID); !done || body != "three" || !slices.Equal(keys, []string{"0"}) {
					t.Errorf("the index has %q in %q", body, keys)
				}
			})
		}
	}
}

// The slower one has put the old text there, and fails once the faster one has marked the new. Its next try can't go by that mark.
func TestAnOldTextThatIsLeftBehindGoesWithTheNextTry(t *testing.T) {
	w := newWorld(t)
	note := w.writes("", "one", nil)
	note = w.writes("", "two", &note)
	fails, mayDo := false, w.vectors.Refuse
	w.vectors.Refuse = func(r vectortest.Request) string {
		if fails && r.Operation == "DeleteVectors" {
			return "InternalServerException"
		}
		return mayDo(r)
	}
	w.vectors.Before = func(r vectortest.Request) {
		if r.Operation != "PutVectors" || fails {
			return
		}
		w.vectors.Before = nil
		note = w.writes("", "three", &note)
		if _, err := index(t, w, fmt.Sprintf(changed, note.MessageID)); err != nil {
			t.Error(err)
		}
		fails = true
	}
	event := fmt.Sprintf(changed, note.MessageID)
	if _, err := index(t, w, event); err == nil {
		t.Fatal("it doesn't fail")
	}
	if body, _ := w.has(note.MessageID); body != "two" {
		t.Fatalf("the index has %q, so this tests nothing", body)
	}
	fails = false
	if _, err := indexTry(t, w, event, 2); err != nil {
		t.Fatal(err)
	}
	if body, _ := w.has(note.MessageID); body != "three" {
		t.Errorf("the index has %q", body)
	}
}

// A message can say again what it said before, and then its content has the same version as before.
func TestAMessageThatIsChangedBackWhileItIsIndexed(t *testing.T) {
	w := newWorld(t)
	note := w.writes("", "one", nil)
	first := note.Version
	event := fmt.Sprintf(changed, note.MessageID)
	w.vectors.Before = func(r vectortest.Request) {
		if r.Operation != "PutVectors" {
			return
		}
		w.vectors.Before = nil
		note = w.writes("A subject", strings.Repeat(strings.Repeat("Made up ", 400)+"\n\n", 3), &note)
		if _, err := index(t, w, event); err != nil {
			t.Error(err)
		}
		if _, keys := w.has(note.MessageID); len(keys) < 3 {
			t.Errorf("the index has only %q, so this tests nothing", keys)
		}
		note = w.writes("", "one", &note)
	}
	for range 2 { // the event of the saving, and that of the last change
		if _, err := index(t, w, event); err != nil {
			t.Fatal(err)
		}
	}
	if body, keys := w.has(note.MessageID); note.Version != first || body != "one" || !slices.Equal(keys, []string{"0"}) {
		t.Errorf("the index has %q in %q", body, keys)
	}
}

func TestAChangedMessageGivesOneEvent(t *testing.T) {
	w := newWorld(t)
	note := w.writes("", "secret", nil)
	w.writes("", "secret too", &note)
	reply, err := dynamodb.NewFromConfig(w.Config).Scan(t.Context(), &dynamodb.ScanInput{TableName: aws.String(threadstest.Table)})
	if err != nil {
		t.Fatal(err)
	}
	definition := defined(t, "message-changed")
	var events []string
	for _, item := range reply.Items {
		if row := plain(item); definition.wants(t, row) {
			events = append(events, definition.write(t, row))
		}
	}
	if len(events) != 1 || strings.Contains(events[0], "secret") {
		t.Fatalf("the events are %q", events)
	}
	var happened Happened
	if err := json.Unmarshal([]byte(events[0]), &happened); err != nil {
		t.Fatal(err)
	}
	want := Event{Name: "message.changed", Type: madeuptype.Note, MessageID: note.MessageID, ThreadID: note.ThreadID}
	if happened.Account != "a1" || happened.Commit == "" || !slices.Equal(happened.Events, []Event{want}) {
		t.Errorf("the event is %+v", happened)
	}
	if lines, err := index(t, w, events[0]); err != nil || len(lines) != 2 || lines[1]["message"] != note.MessageID {
		t.Errorf("the function logs %v, with the error %v", lines, err)
	}
}

// event is what rdk made of the event in rdk/main.yaml, as far as that uses it.
type event struct {
	Name   string   `json:"event"`
	On     []string `json:"on"`
	Filter struct {
		New map[string]struct {
			Any []struct {
				EndsWith string            `json:"ends_with"`
				HasItem  map[string]string `json:"has_item"`
			} `json:"any"`
		} `json:"new"`
	} `json:"filter"`
	Reshape struct {
		Fields map[string]struct {
			From []string `json:"from"`
		} `json:"fields"`
	} `json:"reshape"`
}

func defined(t *testing.T, name string) event {
	t.Helper()
	data, err := os.ReadFile("../../rdk-managed/table-relay/tables/main.json")
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Events []event `json:"events"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	for _, e := range settings.Events {
		if e.Name == name {
			if !slices.Equal(e.On, []string{"added"}) || len(e.Filter.New) == 0 {
				t.Fatal("it isn't only for some of the rows that are added")
			}
			return e
		}
	}
	t.Fatalf("no event is called %s", name)
	return event{}
}

// plain is a row as the event has it, less the kinds of value that no event has.
func plain(item rows.Item) map[string]any {
	row := map[string]any{}
	for name, value := range item {
		row[name] = plainValue(value)
	}
	return row
}

func plainValue(value types.AttributeValue) any {
	switch v := value.(type) {
	case *types.AttributeValueMemberS:
		return v.Value
	case *types.AttributeValueMemberM:
		return plain(v.Value)
	case *types.AttributeValueMemberL:
		list := make([]any, len(v.Value))
		for i, item := range v.Value {
			list[i] = plainValue(item)
		}
		return list
	default:
		return nil
	}
}

func (e event) wants(t *testing.T, row map[string]any) bool {
	t.Helper()
	for name, field := range e.Filter.New {
		if len(field.Any) != 1 {
			t.Fatalf("this test knows only one test for a field, and %s has %d", name, len(field.Any))
		}
		switch test := field.Any[0]; {
		case test.EndsWith != "":
			if value, _ := row[name].(string); !strings.HasSuffix(value, test.EndsWith) {
				return false
			}
		case test.HasItem["S"] != "":
			if list, _ := row[name].([]any); !slices.Contains(list, any(test.HasItem["S"])) {
				return false
			}
		default:
			t.Fatalf("this test doesn't know the test for %s", name)
		}
	}
	return true
}

func (e event) write(t *testing.T, row map[string]any) string {
	t.Helper()
	written := map[string]any{}
	for name, field := range e.Reshape.Fields {
		if len(field.From) != 2 || field.From[0] != "new" || row[field.From[1]] == nil {
			t.Fatalf("the row has nothing for %s", name)
		}
		written[name] = row[field.From[1]]
	}
	data, err := json.Marshal(written)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
