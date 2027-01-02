package ingest

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit/committest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const postCommit = "POST /sys/v1/types/{type}/accounts/{acct}/messages:commit"

// uploaded is AWS with the made-up type registered, the account a1, and a message whose only file is there: this
// content.json. It gives the file's hash too.
func uploaded(t *testing.T, content string) (config aws.Config, contentHash string) {
	t.Helper()
	var zipped bytes.Buffer
	z := gzip.NewWriter(&zipped)
	_, err := z.Write([]byte(content))
	if err != nil || z.Close() != nil {
		t.Fatal("the content can't be zipped")
	}
	sum := sha256.Sum256(zipped.Bytes())
	contentHash = hex.EncodeToString(sum[:])
	config = awstest.New(t, dynamotest.NewTable(t, dynamotest.Faults{}), awstest.NewBucket()).Config()
	if _, err := dynamodb.NewFromConfig(config).PutItem(t.Context(), &dynamodb.PutItemInput{
		TableName: aws.String("main"), Item: rows.SettingsItem("a1", rows.Settings{Language: "en"}),
	}); err != nil {
		t.Fatal(err)
	}
	if reply := sendWith(t, putManifest, config, "a1", manifestJSON(t, nil)); reply.Status != http.StatusNoContent {
		t.Fatalf("the type isn't registered: %s", reply.Body)
	}
	prepared, err := intake.New(config, config, "main", "files", "a1").Prepare(t.Context(), "madeup", "k", []intake.File{{
		ID: "content", Role: "content", Size: int64(zipped.Len()), SHA256: contentHash, MediaType: "application/json",
	}})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, prepared.Uploads[0].URL, &zipped)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range prepared.Uploads[0].Headers {
		request.Header.Set(name, value)
	}
	reply, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal("the file wasn't uploaded")
	}
	_ = reply.Body.Close()
	if reply.StatusCode != http.StatusOK {
		t.Fatalf("the upload's status is %d", reply.StatusCode)
	}
	return config, contentHash
}

const madeUpContent = `{"contractVersion":1,"display":{"text":"a"},"text":{"body":"a","full":"a"}}`

// envelope is one for that message, with these fields added.
func envelope(contentHash, more string) string {
	return fmt.Sprintf(`{"contractVersion":1,"dedupeKey":"k","deliveryId":"d","direction":"in","sortAt":"2026-12-30T00:15:00Z",`+
		`"senderVerified":"yes","content":{"file":"content","sha256":%q}%s}`, contentHash, more)
}

func committed(t *testing.T) apitest.Reply {
	t.Helper()
	config, contentHash := uploaded(t, madeUpContent)
	return sendWith(t, postCommit, config, "a1", envelope(contentHash, `,"variables":{"suspect":true,"own":1}`))
}

func TestCommitMessage(t *testing.T) {
	invalid := func(place string) string {
		return `{"error":{"fields":[{"in":"body","name":"` + place + `"}],"kind":"invalidRequest"}}`
	}
	const missing = `{"error":{"kind":"conflict"}}`
	for name, tc := range map[string]struct {
		content, account, more string
		status                 int
		want                   string // how the reply starts
	}{
		"stored": {
			madeUpContent, "a1", "", http.StatusOK,
			`{"messageId":"` + intake.MessageID("a1", "madeup", "k") + `","threadId":"`,
		},
		// So that a type can use a newer contract than core's.
		"fields that core doesn't know": {
			madeUpContent, "a1", `,"extra":1,"participants":[{"role":"from","address":{"kind":"madeup","value":"a","extra":1},"extra":1}],` +
				`"threading":{"own":"o","weak":{"key":"w","withinDays":1,"extra":1},"extra":1},"hints":{"extra":1},` +
				`"about":{"key":"k","name":"n","state":"good","extra":1}`, http.StatusOK,
			`{"messageId":"` + intake.MessageID("a1", "madeup", "k") + `","threadId":"`,
		},
		"no such account":    {madeUpContent, "a2", "", http.StatusNotFound, `{"error":{"kind":"notFound"}}`},
		"a file not there":   {madeUpContent, "a1", `,"files":[{"id":"raw","role":"raw"}]`, http.StatusConflict, missing},
		"a bad content.json": {`{}`, "a1", "", http.StatusBadRequest, invalid("/content")},
		"before 1970":        {madeUpContent, "a1", `,"sortAt":"1969-12-31T23:59:59Z"`, http.StatusBadRequest, invalid("/sortAt")},
		// Rules of the contract that the API's document doesn't have.
		"a variable's name": {
			madeUpContent, "a1", `,"variables":{"Own":1}`, http.StatusBadRequest, `{"error":{"fields":[{"in":"body","name":"/variables`,
		},
		"a variable's value":      {madeUpContent, "a1", `,"variables":{"own":[]}`, http.StatusBadRequest, invalid("/variables/own")},
		"suspect isn't a boolean": {madeUpContent, "a1", `,"variables":{"suspect":"no"}`, http.StatusBadRequest, invalid("/variables/suspect")},
		"two files with one ID": {
			madeUpContent, "a1", `,"files":[{"id":"a","role":"raw"},{"id":"a","role":"raw"}]`, http.StatusBadRequest, invalid("/files/1/id"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			config, contentHash := uploaded(t, tc.content)
			body := envelope(contentHash, tc.more)
			if strings.Contains(tc.more, "sortAt") {
				body = strings.Replace(body, `"sortAt":"2026-12-30T00:15:00Z",`, "", 1)
			}
			reply := sendWith(t, postCommit, config, tc.account, body)
			if reply.Status != tc.status || !strings.HasPrefix(reply.Body, tc.want) {
				t.Errorf("the reply is %d %s", reply.Status, reply.Body)
			}
			apitest.Check(t, "commitMessage", reply)
		})
	}
}

func TestCommitMessageTellsTheListeners(t *testing.T) {
	config, contentHash := uploaded(t, madeUpContent)
	caller := &limited{t: t, aws: config, account: "a1", heard: &committest.Heard{}}
	var got struct{ ThreadID string }
	reply := sendAs(t, caller, postCommit, "a1", envelope(contentHash, ""))
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || got.ThreadID == "" {
		t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
	}
	caller.heard.Expect(t, "a new message, and the label that the account starts with", "a1/"+got.ThreadID, "a1/")
	sendAs(t, caller, postCommit, "a1", envelope(contentHash, ""))
	caller.heard.Expect(t, "a repeat")
}

func TestCommitMessageWhenAWSFails(t *testing.T) {
	denied := func(dynamotest.Request) (int, string) { return dynamotest.Denied() }
	reply := send(t, postCommit, denied, envelope(strings.Repeat("a", 64), ""))
	if reply.Status != http.StatusInternalServerError {
		t.Errorf("the status is %d", reply.Status)
	}
	apitest.Check(t, "commitMessage", reply)
}

// It isn't the conflict that means that the type should prepare the message again.
func TestCommitMessageOfATypeThatIsNotRegistered(t *testing.T) {
	reply := send(t, postCommit, func(dynamotest.Request) (int, string) { return http.StatusOK, `{}` }, envelope(strings.Repeat("a", 64), ""))
	if reply.Status != http.StatusConflict || reply.Body != `{"error":{"fields":[{"in":"path","name":"type"}],"kind":"conflict"}}` {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
	apitest.Check(t, "commitMessage", reply)
}

func TestAMessageKeepsItsAudience(t *testing.T) {
	config, contentHash := uploaded(t, madeUpContent)
	if reply := sendWith(t, postCommit, config, "a1", envelope(contentHash, "")); reply.Status != http.StatusOK {
		t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
	}
	reply, err := dynamodb.NewFromConfig(config).GetItem(t.Context(), &dynamodb.GetItemInput{
		TableName: aws.String("main"), Key: rows.MessageKey("a1", intake.MessageID("a1", "madeup", "k")), ConsistentRead: aws.Bool(true),
	})
	if err != nil || !reflect.DeepEqual(reply.Item["audience"], rows.Text("participants")) {
		t.Errorf("the audience is %v, with the error %v", reply.Item["audience"], err)
	}
}

// rdk refuses a body over a size that it works out from the patterns in the document. It mustn't be under the contract's.
// The characters are ones that Go's older JSON package writes in 6 bytes, which mustn't count.
func TestTheBiggestEnvelopeIsTaken(t *testing.T) {
	config, contentHash := uploaded(t, madeUpContent)
	person := `{"role":"to","address":{"kind":"madeup","value":"` + strings.Repeat("<", 1000) + `"}}`
	people := strings.Repeat(person+",", 900)
	body := envelope(contentHash, `,"participants":[`+strings.TrimSuffix(people, ",")+`]`)
	if len(body) < 900_000 || len(body) > contract.MaxEnvelopeBytes {
		t.Fatalf("the envelope has %d bytes", len(body))
	}
	if reply := sendWith(t, postCommit, config, "a1", body); reply.Status != http.StatusOK {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
	if most := apitest.Route(t, "ingest", "commitMessage", (&Handler{}).CommitMessage).Body.MaxBytes; most <= contract.MaxEnvelopeBytes {
		t.Errorf("rdk takes only %d bytes", most)
	}
}

// The API's document has the contract's envelope written out again, as rdk reads one document only.
func TestTheDocumentHasTheContractsEnvelope(t *testing.T) {
	sameSchema(t, "Envelope", contract.EnvelopeSchema(), func(want map[string]any) {
		// What rdk can't check. TestCommitMessage shows that core's code does.
		without(t, want, "variables", "propertyNames", "properties")["additionalProperties"] = map[string]any{}
	})
}

// sameSchema fails the test unless the API's document has the contract's schema, once that is changed.
func sameSchema(t *testing.T, name string, contracts []byte, change func(want map[string]any)) {
	t.Helper()
	raw, err := os.ReadFile("../../rdk-managed/api/ingest/schemas.json") // rdk makes it from api/openapi.yaml
	if err != nil {
		t.Fatal(err)
	}
	theirs, ours := parse(t, contracts), parse(t, raw)
	defs := ours["$defs"].(map[string]any)
	want := plain(theirs, theirs["$defs"].(map[string]any)).(map[string]any)
	got := plain(defs["schema."+name], defs).(map[string]any)
	change(want)
	if !reflect.DeepEqual(got, want) {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		t.Errorf("the document has\n%s, and the contract\n%s", g, w)
	}
}

// without takes these rules away from a field of a schema, and gives the rest.
func without(t *testing.T, schema map[string]any, field string, rules ...string) map[string]any {
	t.Helper()
	of := schema["properties"].(map[string]any)[field].(map[string]any)
	for _, rule := range rules {
		if of[rule] == nil {
			t.Errorf("the contract has no %s for %s, so this test needs a change", rule, field)
		}
		delete(of, rule)
	}
	return of
}

func parse(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// longest has the patterns that let a text be only so long. The document gives that as a maxLength too, as rdk asks of a
// request's texts, and the contract doesn't, as it means the same.
var longest = map[string]float64{
	"^[0-9a-f]{64}$":           64,
	"^[a-z][a-zA-Z0-9]{0,31}$": 32,
	"^[a-z][a-zA-Z0-9]{0,39}$": 40,
	"^[a-z][a-z0-9-]{0,31}$":   32,
	`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-5][0-9](\.[0-9]{1,9})?Z$`: 30,
}

// plain writes a schema in one way: with what each reference leads to in its place, no words, and the rules that the
// document says in another way.
func plain(value any, defs map[string]any) any {
	switch v := value.(type) {
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = plain(v[i], defs)
		}
		return out
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok && v["type"] != "integer" { // beside that, it is only the size of Go's type
			return plain(defs[strings.TrimPrefix(ref, "#/$defs/")], defs)
		}
		out := map[string]any{}
		for name, of := range v {
			switch _, isText := of.(string); {
			case name == "$defs":
			case isText && (name == "description" || name == "title" || name == "$id" || name == "$schema" || name == "$ref"):
			case name == "const":
				out["enum"] = []any{of}
			case of == "^[A-Za-z0-9_-]{1,64}$":
				out["pattern"], out["maxLength"] = "^[A-Za-z0-9_-]+$", 64.0
			case name == "pattern" && longest[of.(string)] > 0:
				out["pattern"], out["maxLength"] = of, longest[of.(string)]
			default:
				out[name] = plain(of, defs)
			}
		}
		return out
	default:
		return v
	}
}
