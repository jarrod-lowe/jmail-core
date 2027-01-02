package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	calls "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// newWriter is a reader that also knows a type that saves, one that sends, and one with no form.
func newWriter(t *testing.T, w *threadstest.World) *reader {
	t.Helper()
	r := newReader(t, w)
	r.types = twoTypes(t)
	maps.Copy(r.types, typesAre(t, madeuptype.Manifest(madeuptype.Sample), madeuptype.Manifest(madeuptype.Note)))
	return r
}

// writes saves a message. There is no key in the request if it is empty.
func writes(t *testing.T, caller limits.Limits, account, key, body string) apitest.Reply {
	t.Helper()
	headers := map[string]string{}
	if key != "" {
		headers["idempotency-key"] = key
	}
	reply := sendHeaders(t, caller, postMessage, map[string]string{"acct": account}, "", body, claims(), headers)
	apitest.Check(t, "createMessage", reply)
	return reply
}

// aNote is the body of a request for one, which is for this thread unless that is empty.
func aNote(text, thread string) string {
	wanted := ""
	if thread != "" {
		wanted = fmt.Sprintf(`"wantedThread":%q,`, thread)
	}
	return fmt.Sprintf(`{"type":%q,%s"fields":{"text":{"format":"text/plain","value":%q}}}`, madeuptype.Note, wanted, text)
}

func savedMessage(t *testing.T, w *threadstest.World, key, body string) calls.SavedMessage {
	t.Helper()
	reply := writes(t, newWriter(t, w), "a1", key, body)
	var got calls.SavedMessage
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || reply.Status != http.StatusOK || reply.CacheControl != "no-store" {
		t.Fatalf("the reply is %d %s, with the cache control %q", reply.Status, reply.Body, reply.CacheControl)
	}
	return got
}

func TestCreateMessage(t *testing.T) {
	w := threadstest.New(t, "a1")
	mail := w.Store(saying("Hello", ""), nil)
	in := savedMessage(t, w, "k1", aNote("Ring the plumber", mail.ThreadID))
	read := threadOf(t, w, mail.ThreadID, "content=auto")
	if note := read.Messages[0]; in.Version != note.Content.Version || !note.CanChange || note.EditedAt != nil || read.Messages[1].CanChange {
		t.Errorf("of the version %q, the messages are %+v", in.Version, read.Messages)
	}
	if in.Thread.Id != mail.ThreadID || in.Thread.Rev != read.Thread.Rev || in.Thread.Count != 2 || len(read.Messages) != 2 {
		t.Fatalf("the reply has the thread %+v, and that is %+v", in.Thread, read.Thread)
	}
	if note := read.Messages[0]; note.Id != in.MessageId || note.Type != madeuptype.Note || !note.Seen || note.Content.Body == nil ||
		note.Content.Body.Text != "Ring the plumber" {
		t.Errorf("the note is %+v", note)
	}
	if again := savedMessage(t, w, "k1", aNote("Ring the plumber", mail.ThreadID)); again.MessageId != in.MessageId || again.Version != in.Version || again.Thread.Rev != in.Thread.Rev {
		t.Errorf("a repeat gives %+v, and not %+v", again, in)
	}

	alone := savedMessage(t, w, "k2", aNote("Buy milk", ""))
	if alone.Thread.Id == mail.ThreadID || alone.Thread.Count != 1 || alone.Thread.Preview != "Buy milk" || !alone.Thread.Seen {
		t.Errorf("a note of its own is in %+v", alone.Thread)
	}
	gone := savedMessage(t, w, "k3", aNote("Buy tea", madeUpThread))
	if gone.Thread.Id == madeUpThread || gone.Thread.Count != 1 {
		t.Errorf("a note for a thread that isn't there is in %+v", gone.Thread)
	}
}

// The type may have registered with another form since, or be gone. What was saved stays saved.
func TestARepeatIsNotCheckedAgain(t *testing.T) {
	w := threadstest.New(t, "a1")
	body := aNote("Made up", "")
	first := savedMessage(t, w, "k", body)
	short := madeuptype.Manifest(madeuptype.Note)
	short.Compose.Fields[0].MaxLength = 3
	for name, c := range map[string]struct {
		types map[string]string
		wrong string
	}{
		"a shorter form": {typesAre(t, short), `"why":"tooLong"`}, "no such type": {nil, `"why":"notThere"`},
	} {
		caller := newReader(t, w)
		caller.types = c.types
		var again calls.SavedMessage
		reply := writes(t, caller, "a1", "k", body)
		if err := json.Unmarshal([]byte(reply.Body), &again); err != nil || reply.Status != http.StatusOK || again.MessageId != first.MessageId {
			t.Errorf("%s: a repeat gives %d %s", name, reply.Status, reply.Body)
		}
		if reply := writes(t, caller, "a1", "k2", body); reply.Status != http.StatusBadRequest || !strings.Contains(reply.Body, c.wrong) {
			t.Errorf("%s: a new one gives %d %s", name, reply.Status, reply.Body)
		}
	}
}

func TestCreateMessageRefuses(t *testing.T) {
	w := threadstest.New(t, "a1")
	savedMessage(t, w, "used", aNote("Made up", ""))
	files := len(w.Files.Files())
	other := func(kind, fields string) string { return fmt.Sprintf(`{"type":%q,"fields":{%s}}`, kind, fields) }
	text := func(format, value string) string {
		return fmt.Sprintf(`"text":{"format":%q,"value":%q}`, format, value)
	}
	wrong := func(name, why string) string {
		return fmt.Sprintf(`{"error":{"fields":[{"in":"body","name":%q,"why":%q}],"kind":"invalidRequest"}}`, name, why)
	}
	good := text("text/plain", "Made up")
	for name, c := range map[string]struct {
		key, body string
		status    int
		want      string
	}{
		"no such type":      {"k", other("nothing", good), http.StatusBadRequest, wrong("/type", "notThere")},
		"a type of no form": {"k", other("madeup", good), http.StatusBadRequest, wrong("/type", "noForm")},
		"a type that sends": {"k", other(madeuptype.Sample, good), http.StatusBadRequest, wrong("/type", "notYet")},
		"no text":           {"k", other(madeuptype.Note, ""), http.StatusBadRequest, wrong("/fields/text", "missing")},
		"another format":    {"k", other(madeuptype.Note, text("text/html", "a")), http.StatusBadRequest, wrong("/fields/text/format", "notInForm")},
		"a field that it hasn't": {"k", other(madeuptype.Note, `"subject":"a",`+good), http.StatusBadRequest,
			wrong("/fields/subject", "notInForm")},
		"a key that is used": {"used", aNote("Something else", ""), http.StatusConflict,
			`{"error":{"fields":[{"in":"header","name":"Idempotency-Key"}],"kind":"conflict"}}`},
	} {
		isReply(t, name, writes(t, newWriter(t, w), "a1", c.key, c.body), c.status, c.want)
	}
	for name, body := range map[string]string{
		"no fields": `{"type":"sampleNote"}`, "no type": `{"fields":{}}`,
		"too long": aNote(strings.Repeat("a", contract.MaxText+1), ""),
	} {
		if reply := writes(t, newWriter(t, w), "a1", "k", body); reply.Status != http.StatusBadRequest {
			t.Errorf("%s: the status is %d", name, reply.Status)
		}
	}
	if reply := writes(t, newWriter(t, w), "a1", "", aNote("Made up", "")); reply.Status != http.StatusBadRequest {
		t.Errorf("without a key, the status is %d", reply.Status)
	}
	isReply(t, "another account", writes(t, newWriter(t, w), "a2", "k", other("nothing", good)), http.StatusNotFound, `{"error":{"kind":"notFound"}}`)
	if now := len(w.Files.Files()); now != files {
		t.Errorf("there are %d files, and not %d", now, files)
	}
}
