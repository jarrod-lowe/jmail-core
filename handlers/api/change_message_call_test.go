package api

import (
	"encoding/json"
	"fmt"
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

// changes changes a message. There is no key in the request if it is empty.
func changes(t *testing.T, caller limits.Limits, account, message, key, body string) apitest.Reply {
	t.Helper()
	headers := map[string]string{}
	if key != "" {
		headers["idempotency-key"] = key
	}
	reply := sendHeaders(t, caller, patchMessage, map[string]string{"acct": account, "message": message}, "", body, claims(), headers)
	apitest.Check(t, "changeMessage", reply)
	return reply
}

// aChange is the body of a request that makes this version of a note say this.
func aChange(version, text string) string {
	return fmt.Sprintf(`{"version":%q,"fields":{"text":{"format":"text/plain","value":%q}}}`, version, text)
}

func changedMessage(t *testing.T, w *threadstest.World, message, key, body string) calls.SavedMessage {
	t.Helper()
	reply := changes(t, newWriter(t, w), "a1", message, key, body)
	var got calls.SavedMessage
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || reply.Status != http.StatusOK || reply.CacheControl != "no-store" {
		t.Fatalf("the reply is %d %s, with the cache control %q", reply.Status, reply.Body, reply.CacheControl)
	}
	return got
}

func TestChangeMessage(t *testing.T) {
	w := threadstest.New(t, "a1")
	note := savedMessage(t, w, "k1", aNote("Ring the plumber", ""))
	was := threadOf(t, w, note.Thread.Id, "").Messages[0]
	same := changedMessage(t, w, note.MessageId, "k2", aChange(note.Version, "Ring the plumber"))
	if same.Version != note.Version || same.Thread.Rev != note.Thread.Rev {
		t.Errorf("with the same text, it gives %+v, and was %+v", same, note)
	}
	got := changedMessage(t, w, note.MessageId, "k3", aChange(note.Version, "Ring the electrician"))
	read := threadOf(t, w, note.Thread.Id, "content=auto")
	now := read.Messages[0]
	if got.MessageId != note.MessageId || got.Version == note.Version || got.Version != now.Content.Version ||
		got.Thread.Rev != read.Thread.Rev || got.Thread.Rev == note.Thread.Rev || got.Thread.Preview != "Ring the electrician" {
		t.Errorf("it gives %+v, and the thread is %+v", got, read)
	}
	if len(read.Messages) != 1 || now.Content.Body.Text != "Ring the electrician" || now.EditedAt == nil || !now.CanChange || !now.SortAt.Equal(was.SortAt) {
		t.Errorf("the message is %+v", now)
	}

	changedMessage(t, w, note.MessageId, "k4", aChange(got.Version, "Ring nobody"))
	if again := changedMessage(t, w, note.MessageId, "k3", aChange(note.Version, "Ring the electrician")); again.Version != got.Version {
		t.Errorf("a repeat gives the version %s, and not its own %s", again.Version, got.Version)
	}
	if again := savedMessage(t, w, "k1", aNote("Ring the plumber", "")); again.Version != note.Version {
		t.Errorf("a repeat of the first request gives the version %s, and not its own %s", again.Version, note.Version)
	}
}

func TestChangeMessageRefuses(t *testing.T) {
	w := threadstest.New(t, "a1")
	mail := w.Store(saying("Hello", ""), nil)
	first := savedMessage(t, w, "used", aNote("one", ""))
	note := changedMessage(t, w, first.MessageId, "k1", aChange(first.Version, "two"))
	files := len(w.Files.Files())
	short := newWriter(t, w)
	form := madeuptype.Manifest(madeuptype.Note)
	form.Compose.Fields[0].MaxLength = 3
	short.types = typesAre(t, form)
	gone := newWriter(t, w)
	gone.types = nil
	good := aChange(note.Version, "Made up")
	wrong := func(in, name, why string) string {
		if why != "" {
			why = fmt.Sprintf(`,"why":%q`, why)
		}
		return fmt.Sprintf(`{"error":{"fields":[{"in":%q,"name":%q%s}],"kind":"invalidRequest"}}`, in, name, why)
	}
	conflicts := func(in, name string) string {
		return fmt.Sprintf(`{"error":{"fields":[{"in":%q,"name":%q}],"kind":"conflict"}}`, in, name)
	}
	for name, c := range map[string]struct {
		caller                      limits.Limits
		account, message, key, body string
		status                      int
		want                        string
	}{
		"another account":      {nil, "a2", note.MessageId, "k", good, http.StatusNotFound, noSuch},
		"no such message":      {nil, "a1", madeUpThread, "k", good, http.StatusNotFound, noSuch},
		"nobody wrote it here": {nil, "a1", mail.MessageID, "k", good, http.StatusBadRequest, wrong("path", "message", "")},
		"too long now":         {short, "a1", note.MessageId, "k", good, http.StatusBadRequest, wrong("body", "/fields/text", "tooLong")},
		"no such type now":     {gone, "a1", note.MessageId, "k", good, http.StatusBadRequest, wrong("body", "/type", "notThere")},
		"no text": {nil, "a1", note.MessageId, "k", fmt.Sprintf(`{"version":%q,"fields":{}}`, note.Version), http.StatusBadRequest,
			wrong("body", "/fields/text", "missing")},
		"changed since":      {nil, "a1", note.MessageId, "k", aChange(first.Version, "Made up"), http.StatusConflict, conflicts("body", "/version")},
		"a key that is used": {nil, "a1", note.MessageId, "used", good, http.StatusConflict, conflicts("header", "Idempotency-Key")},
	} {
		if c.caller == nil {
			c.caller = newWriter(t, w)
		}
		isReply(t, name, changes(t, c.caller, c.account, c.message, c.key, c.body), c.status, c.want)
	}
	for name, body := range map[string]string{
		"no version": `{"fields":{}}`, "no fields": fmt.Sprintf(`{"version":%q}`, note.Version), "a bad version": aChange("1", "Made up"),
		"too long": aChange(note.Version, strings.Repeat("a", contract.MaxText+1)),
	} {
		if reply := changes(t, newWriter(t, w), "a1", note.MessageId, "k", body); reply.Status != http.StatusBadRequest {
			t.Errorf("%s: the status is %d", name, reply.Status)
		}
	}
	if reply := changes(t, newWriter(t, w), "a1", note.MessageId, "", good); reply.Status != http.StatusBadRequest {
		t.Errorf("without a key, the status is %d", reply.Status)
	}
	if now := len(w.Files.Files()); now != files {
		t.Errorf("there are %d files, and not %d", now, files)
	}
	if read := threadOf(t, w, note.Thread.Id, "").Messages[0]; read.Content.Version != note.Version {
		t.Error("the message has changed")
	}
}
