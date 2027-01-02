package intake

import (
	"encoding/json/v2"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/files"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

var noteType = madeuptype.Manifest(madeuptype.Note)

func (w *world) save(writing Writing) Committed {
	w.Helper()
	got, err := w.intake.Save(w.Context(), w.heard, noteType, writing)
	w.must(err)
	return got
}

// envelopes gives the names and the parts of the files with the envelopes of a message.
func (w *world) envelopes(message string) map[string]keptEnvelope {
	w.Helper()
	found := map[string]keptEnvelope{}
	for name, data := range w.bucket.Files() {
		if rest, ok := strings.CutPrefix(name, files.OfMessage("a1", message)); ok && strings.HasPrefix(rest, envelopeFile) {
			var kept keptEnvelope
			w.must(json.Unmarshal(data, &kept))
			found[rest] = kept
		}
	}
	return found
}

func TestSaveStoresWhatAPersonWrote(t *testing.T) {
	w := newWorld(t)
	got := w.save(Writing{Key: "k", User: "u1", WantedThread: "t9", Text: "Ring  the\nplumber"})
	w.heard.Expect(t, "saving", "a1/"+got.ThreadID, "a1/") // the other is for its copy of the starting rules
	row := w.one("M#")
	for name, want := range map[string]string{
		rows.PK: "A#a1#M#" + got.MessageID, "type": "sampleNote", "audience": "account", "direction": "out", "thread": got.ThreadID,
		"writtenBy": "u1", "wantedThread": "t9", "preview": "Ring the plumber", "senderVerified": "unknown",
	} {
		if text(row[name]) != want {
			t.Errorf("the message's %s is %q, and not %q", name, text(row[name]), want)
		}
	}
	if who := text(w.one("LOG")["who"]); who != "user#u1" {
		t.Errorf("the log says that it was %s", who)
	}
	w.isIn(got.ThreadID, "inbox", lists.ByCore, "")

	content := promisedFiles(rows.Item{"files": listOf([]types.AttributeValue{row["content"]})})[0]
	data, err := files.ReadContent(t.Context(), w.intake.reader, "files", files.Name("a1", got.MessageID, content.ID, content.SHA256))
	w.must(err)
	parsed, err := contract.ParseContent(data)
	w.must(err)
	if want := "Ring  the\nplumber"; parsed.Display.Text != want || parsed.Text.Body != want || parsed.Text.Full != want {
		t.Errorf("content.json has %+v", parsed)
	}

	// With the files, this has to be all that a restore needs.
	kept := w.envelopes(got.MessageID)
	one, ok := kept[text(row["envelope"])]
	if len(kept) != 1 || !ok {
		t.Fatalf("there are %d envelopes, and the row's is among them: %t", len(kept), ok)
	}
	if one.Type != "sampleNote" || one.Thread != got.ThreadID || one.WantedThread != "t9" || one.WrittenBy != "u1" || one.Save != 1 ||
		len(one.Files) != 1 || one.Files[0] != keptFile(content) || one.Envelope.Content.SHA256 != content.SHA256 {
		t.Errorf("the envelope is kept as %+v", one)
	}
	if err := one.Envelope.Validate(); err != nil {
		t.Errorf("the envelope isn't as the contract has it: %v", err)
	}
}

func TestTheSameRequestSavesOnce(t *testing.T) {
	w := newWorld(t)
	writing := Writing{Key: "k", User: "u1", Text: "Made up"}
	first := w.save(writing)
	for name, after := range map[string]time.Duration{"at once": time.Second, "after the request is forgotten": 3 * repeats.Kept} {
		w.intake.now = func() time.Time { return now.Add(after) }
		if again := w.save(writing); again != first {
			t.Errorf("%s: a repeat gives %+v, and not %+v", name, again, first)
		}
		if w.one("M#"); len(w.rows("T#")) != 2 || len(w.envelopes(first.MessageID)) != 1 {
			t.Errorf("%s: a repeat stored something", name)
		}
		other := writing
		other.Text = "Something else"
		files := len(w.bucket.Files())
		if _, err := w.intake.Save(t.Context(), w.heard, noteType, other); !errors.Is(err, repeats.ErrKeyUsed) {
			t.Errorf("%s: another request with the key gives %v", name, err)
		}
		if got := len(w.bucket.Files()); got != files {
			t.Errorf("%s: a refused request left %d files", name, got-files)
		}
	}
	w.intake.now = func() time.Time { return now }
	if _, err := w.intake.Save(t.Context(), w.heard, madeuptype.Manifest("another"), writing); !errors.Is(err, repeats.ErrKeyUsed) {
		t.Errorf("another type with the key gives %v", err)
	}
	if other := w.save(Writing{Key: "k2", User: "u1", Text: "Made up"}); other.MessageID == first.MessageID || other.ThreadID == first.ThreadID {
		t.Error("the same words with another key gave the same message or thread")
	}
}

// The commit was the last thing that happened the first time.
func TestARepeatStoresTheEnvelopeThatIsMissing(t *testing.T) {
	w := newWorld(t)
	writing := Writing{Key: "k", User: "u1", Text: "Made up"}
	got := w.save(writing)
	before := w.envelopes(got.MessageID)
	for name := range before {
		w.bucket.Remove(files.OfMessage("a1", got.MessageID) + name)
	}
	w.intake.now = func() time.Time { return now.Add(time.Hour) }
	writing.User = "u2" // another member of the account, with the same request
	w.save(writing)
	if after := w.envelopes(got.MessageID); len(before) != 1 || !maps.EqualFunc(after, before, func(a, b keptEnvelope) bool {
		return a.Envelope.SortAt.Equal(b.Envelope.SortAt) && a.Thread == b.Thread && a.WrittenBy == "u1" && b.WrittenBy == "u1"
	}) {
		t.Errorf("the envelopes are %v, and not %v", after, before)
	}
}

func TestARefusedMessageLeavesNoFile(t *testing.T) {
	w := newWorld(t)
	writing := Writing{Key: "k", User: "u1", Text: "Made up"}
	_, err := w.intake.Save(t.Context(), w.heard, madeuptype.Manifest("another"), writing)
	w.must(err)
	if _, err := w.intake.Save(t.Context(), w.heard, noteType, writing); !errors.Is(err, repeats.ErrKeyUsed) {
		t.Errorf("a key that is used gives %v", err)
	}
	for name := range w.bucket.Files() {
		if strings.HasPrefix(name, files.OfMessage("a1", MessageID("a1", "sampleNote", "k"))) {
			t.Errorf("there is a file %s", name)
		}
	}
	w.one("M#")
}

// A private message that somebody writes changes nothing that a list shows of a thread with other messages in it.
func TestAPrivateMessageIsQuiet(t *testing.T) {
	note := func(at int) *delivery {
		return &delivery{kind: "sampleNote", message: "n", audience: contract.AudienceAccount, envelope: contract.Envelope{
			Direction: contract.DirectionOut, SortAt: now.Add(time.Duration(at) * time.Hour), Preview: "A note",
		}}
	}
	mail := func(at int) *delivery {
		return &delivery{kind: "sample", message: "m", audience: contract.AudienceParticipants, envelope: contract.Envelope{
			Direction: contract.DirectionIn, SortAt: now.Add(time.Duration(at) * time.Hour), Title: "Mail", Preview: "Some mail",
		}}
	}
	for name, one := range map[string]struct {
		messages               []*delivery
		subject, preview, last string
		lastAt                 int
		unread                 bool
	}{
		"a note alone":               {[]*delivery{note(1)}, "", "A note", "n", 1, false},
		"two notes":                  {[]*delivery{note(1), note(2)}, "", "A note", "n", 2, false},
		"a note after mail":          {[]*delivery{mail(1), note(2)}, "Mail", "Some mail", "m", 1, true},
		"mail after a note":          {[]*delivery{note(1), mail(2)}, "Mail", "Some mail", "m", 2, true},
		"older mail that comes late": {[]*delivery{note(2), mail(1)}, "Mail", "Some mail", "m", 1, true},
		"a note, mail and a note":    {[]*delivery{note(1), mail(2), note(3)}, "Mail", "Some mail", "m", 2, true},
	} {
		thread := rows.Item{}
		for i, d := range one.messages {
			d.addTo(thread, "rev", int64(i+1), false)
		}
		at := now.Add(time.Duration(one.lastAt) * time.Hour)
		if text(thread["subject"]) != one.subject || text(thread["preview"]) != one.preview ||
			text(thread[last]) != rows.Position(at, one.last) || numberOf(thread["lastAt"]) != at.UnixMilli() {
			t.Errorf("%s: the thread is %v", name, thread)
		}
		if isUnread := thread["unread"] != nil && thread["unread"] != boolean(false); one.unread && !isUnread {
			t.Errorf("%s: the thread isn't unread", name)
		}
		if numberOf(thread["count"]) != int64(len(one.messages)) {
			t.Errorf("%s: the count is wrong", name)
		}
	}
}
