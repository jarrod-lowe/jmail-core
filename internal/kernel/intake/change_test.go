package intake

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/files"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// changing is a request of u2's to make a message say this.
func changing(key string, of Committed, text string) Changing {
	return Changing{Writing: Writing{Key: key, User: "u2", Text: text}, Message: of.MessageID, From: of.Version}
}

func (w *world) change(c Changing) Committed {
	w.Helper()
	got, err := w.intake.Change(w.Context(), w.heard, c)
	w.must(err)
	return got
}

// says is the text in the content.json that a message's row names.
func (w *world) says(message string) string {
	w.Helper()
	content, _ := contentOf(w.rows("M#" + message)[0])
	data, err := files.ReadContent(w.Context(), w.intake.reader, "files", files.Name("a1", message, content.ID, content.SHA256))
	w.must(err)
	parsed, err := contract.ParseContent(data)
	w.must(err)
	return parsed.Display.Text
}

func (w *world) at(after time.Duration) { w.intake.now = func() time.Time { return now.Add(after) } }

// events are the names of those in the log, sorted.
func (w *world) events() (names []string) {
	w.Helper()
	for _, item := range w.rows("LOG") {
		if list, ok := item["events"].(*types.AttributeValueMemberL); ok {
			for _, event := range list.Value {
				names = append(names, text(fields(event)["name"]))
			}
		}
	}
	slices.Sort(names)
	return names
}

func TestChangeChangesWhatItSaysAndNothingElse(t *testing.T) {
	w := newWorld(t)
	saved := w.save(Writing{Key: "k", User: "u1", WantedThread: "t9", Text: "Ring the plumber"})
	message, thread := w.one("M#"), w.rowOf(saved.ThreadID)
	w.movedTo(saved.ThreadID, "day")
	w.at(time.Hour)
	got := w.change(changing("c", saved, "Ring the\nelectrician"))
	if got.MessageID != saved.MessageID || got.ThreadID != saved.ThreadID || got.Version == saved.Version || len(got.Version) != 64 {
		t.Errorf("it gives %+v, and was %+v", got, saved)
	}
	if said := w.says(saved.MessageID); said != "Ring the\nelectrician" {
		t.Errorf("it says %q", said)
	}

	row := w.one("M#")
	for name, want := range map[string]string{
		"preview": "Ring the electrician", "editedBy": "u2", "editedAt": now.Add(time.Hour).UTC().Format(time.RFC3339Nano), "writtenBy": "u1",
	} {
		if text(row[name]) != want {
			t.Errorf("the message's %s is %q, and not %q", name, text(row[name]), want)
		}
	}
	if numberOf(row[saves]) != 2 || versionOf(row) != got.Version {
		t.Errorf("it was saved %d times, and is of the version %s", numberOf(row[saves]), versionOf(row))
	}
	for _, changed := range []string{"preview", "editedBy", "editedAt", saves, "content", "envelope", "rev"} {
		delete(row, changed)
		delete(message, changed)
	}
	same(t, "the rest of the message", row, message)

	after := w.rowOf(saved.ThreadID)
	if text(after["preview"]) != "Ring the electrician" || text(after["contentRev"]) == text(thread["contentRev"]) || text(after["rev"]) == text(thread["rev"]) {
		t.Errorf("the thread is %v", after)
	}
	if fields(after["labels"])["day"] == nil || numberOf(after["lastAt"]) != numberOf(thread["lastAt"]) || numberOf(after["count"]) != 1 {
		t.Errorf("the thread has moved: %v", after)
	}
	w.checkVectors(map[string]int64{"2026-12-30": 1})
	if got := w.events(); !slices.Contains(got, "message.changed") || len(got) != 2 {
		t.Errorf("the events are %q", got)
	}

	kept := w.envelopes(saved.MessageID)
	two := kept[text(w.one("M#")["envelope"])]
	if len(kept) != 2 || two.Save != 2 || two.EditedBy != "u2" || !two.EditedAt.Equal(now.Add(time.Hour)) || two.WrittenBy != "u1" ||
		two.WantedThread != "t9" || two.Thread != saved.ThreadID || two.Envelope.Content.SHA256 != got.Version ||
		two.Files[0].SHA256 != got.Version || two.Envelope.DedupeKey != "k" || two.Envelope.Validate() != nil {
		t.Errorf("of %d envelopes, the new one is %+v", len(kept), two)
	}
	for _, one := range kept {
		if one.Save == 1 && (!one.EditedAt.IsZero() || one.EditedBy != "" || !one.Envelope.SortAt.Equal(two.Envelope.SortAt)) {
			t.Errorf("the first is %+v", one)
		}
	}
}

func TestAChangeToTheSameTextChangesNothing(t *testing.T) {
	w := newWorld(t)
	saved := w.save(Writing{Key: "k", User: "u1", Text: "Made up"})
	message, thread, stored := w.one("M#"), w.rowOf(saved.ThreadID), len(w.bucket.Files())
	w.at(time.Hour)
	for range 2 {
		if got := w.change(changing("c", saved, "Made up")); got != saved {
			t.Errorf("it gives %+v, and not %+v", got, saved)
		}
	}
	same(t, "the message", w.one("M#"), message)
	same(t, "the thread", w.rowOf(saved.ThreadID), thread)
	if got := w.events(); len(got) != 1 || len(w.bucket.Files()) != stored {
		t.Errorf("the events are %q, and there are %d files, not %d", got, len(w.bucket.Files()), stored)
	}
	if _, err := w.intake.Change(t.Context(), w.heard, changing("c", saved, "Another")); !errors.Is(err, repeats.ErrKeyUsed) {
		t.Errorf("another request with the key gives %v", err)
	}
}

// A repeat gives what its own request made, whoever changed the message since, and doesn't undo that.
func TestARepeatOfAChange(t *testing.T) {
	w := newWorld(t)
	writing := Writing{Key: "k", User: "u1", Text: "one"}
	saved := w.save(writing)
	first := w.change(changing("c1", saved, "two"))
	if again := w.change(changing("c1", saved, "two")); again != first {
		t.Errorf("a repeat gives %+v, and not %+v", again, first)
	}
	second := w.change(changing("c2", first, "three"))
	message := w.one("M#")
	if again := w.change(changing("c1", saved, "two")); again != first {
		t.Errorf("a repeat after another change gives %+v, and not %+v", again, first)
	}
	for name, after := range map[string]time.Duration{"at once": 0, "after the request is forgotten": 3 * repeats.Kept} {
		w.at(after)
		if again := w.save(writing); again != saved {
			t.Errorf("%s: a repeat of the saving gives %+v, and not %+v", name, again, saved)
		}
	}
	same(t, "the message", w.one("M#"), message)
	if said := w.says(saved.MessageID); said != "three" || len(w.envelopes(saved.MessageID)) != 3 {
		t.Errorf("it says %q, with %d envelopes", said, len(w.envelopes(saved.MessageID)))
	}
	w.at(0)
	back := w.change(changing("c3", second, "one"))
	if back.Version != saved.Version || w.says(saved.MessageID) != "one" || numberOf(w.one("M#")[saves]) != 4 {
		t.Errorf("changed back, it is %+v", back)
	}
}

// The commit was the last thing that happened the first time.
func TestARepeatOfAChangeStoresTheEnvelopeThatIsMissing(t *testing.T) {
	w := newWorld(t)
	saved := w.save(Writing{Key: "k", User: "u1", WantedThread: "t9", Text: "one"})
	w.at(time.Minute)
	w.change(changing("c", saved, "two"))
	before := w.envelopes(saved.MessageID)
	name := text(w.one("M#")["envelope"])
	w.bucket.Remove(files.OfMessage("a1", saved.MessageID) + name)
	w.at(time.Hour)
	again := changing("c", saved, "two")
	again.User = "u3"
	w.change(again)
	after := w.envelopes(saved.MessageID)
	if len(after) != 2 || !maps.EqualFunc(after, before, func(a, b keptEnvelope) bool {
		return a.Save == b.Save && a.EditedBy == b.EditedBy && a.EditedAt.Equal(b.EditedAt)
	}) {
		t.Errorf("the envelopes are %v, and not %v", after, before)
	}
}

func TestChangeRefuses(t *testing.T) {
	w := newWorld(t)
	_, mail := w.stores(said(t, 0, "ana"))
	saved := w.save(Writing{Key: "k", User: "u1", Text: "one"})
	now := w.change(changing("c1", saved, "two"))
	refusal := errors.New("it doesn't fit")
	with := func(c Changing, change func(*Changing)) Changing { change(&c); return c }
	nobodys := changing("x", saved, "secret")
	nobodys.Message = "nothing"
	files, before := len(w.bucket.Files()), w.rows("M#" + saved.MessageID)[0]
	for name, c := range map[string]struct {
		asked Changing
		want  error
	}{
		"no such message":       {nobodys, ErrNotThere},
		"nobody wrote it here":  {changing("x", mail, "secret"), ErrNotWritten},
		"changed since":         {changing("x", saved, "secret"), ErrNewer},
		"changed since to this": {changing("x", saved, "two"), ErrNewer},
		"doesn't fit":           {with(changing("x", saved, "secret"), func(c *Changing) { c.Refusal = refusal }), refusal},
		"a key that is used":    {changing("c1", now, "secret"), repeats.ErrKeyUsed},
		"the key of the saving": {changing("k", now, "one"), repeats.ErrKeyUsed},
	} {
		_, err := w.intake.Change(t.Context(), w.heard, c.asked)
		if !errors.Is(err, c.want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: it gives %v", name, err)
		}
	}
	same(t, "the message", w.rows("M#" + saved.MessageID)[0], before)
	if got := len(w.bucket.Files()); got != files {
		t.Errorf("the refused left %d files", got-files)
	}
	if again := w.change(with(changing("c1", saved, "two"), func(c *Changing) { c.Refusal = refusal })); again != now {
		t.Errorf("a repeat that wouldn't fit any more gives %+v", again)
	}
}

// What a list shows of a thread is of its mail, unless all of it is private.
func TestWhatAListShowsAfterAChange(t *testing.T) {
	w := newWorld(t)
	_, mail := w.stores(said(t, 0, "ana"))
	in := w.save(Writing{Key: "k0", User: "u1", WantedThread: mail.ThreadID, Text: "In it"})
	shown := w.rowOf(mail.ThreadID)
	w.change(changing("c0", in, "Changed in it"))
	if after := w.rowOf(mail.ThreadID); text(after["preview"]) != text(shown["preview"]) || text(after["subject"]) != text(shown["subject"]) {
		t.Errorf("the thread of mail shows %v", after)
	}

	first := w.save(Writing{Key: "k1", User: "u1", Text: "First", Subject: "Of the first"})
	w.at(time.Hour)
	second := w.save(Writing{Key: "k2", User: "u1", WantedThread: first.ThreadID, Text: "Second"})
	if second.ThreadID != first.ThreadID {
		t.Fatal("they aren't in one thread")
	}
	c := changing("c1", first, "The first, changed")
	c.Subject = "Another"
	w.change(c)
	if after := w.rowOf(first.ThreadID); text(after["preview"]) != "Second" || text(after["subject"]) != "Another" {
		t.Errorf("after the first changed, the thread is %v", after)
	}
	w.change(changing("c2", second, "The second, changed"))
	if after := w.rowOf(first.ThreadID); text(after["preview"]) != "The second, changed" || text(after["subject"]) != "Another" {
		t.Errorf("after the last changed, the thread is %v", after)
	}
}

// A search asks for as many as the index can have, so that is never fewer than it does.
func TestAChangeCountsTheVectorsThatItAdds(t *testing.T) {
	w := newWorld(t)
	long := strings.TrimSpace(strings.Repeat(strings.Repeat("Made up ", 400)+"\n\n", 3))
	at := w.save(Writing{Key: "k", User: "u1", Text: "one"})
	w.checkVectors(map[string]int64{"2026-12-30": 1})
	for i, step := range []struct {
		text string
		want int64
	}{{long, 3}, {"two", 3}, {long + "\n\nmore", 3}, {long + "\n\n" + long, 6}} {
		at = w.change(changing(string(rune('a'+i)), at, step.text))
		if got := numberOf(w.one("M#")[vectors]); got != step.want {
			t.Errorf("after change %d, the row says %d and not %d", i, got, step.want)
		}
		w.checkVectors(map[string]int64{"2026-12-30": step.want})
	}
}

// Two devices that started from the same version: one of them wins, and the other hears that there is a newer one.
func TestTwoChangesAtOnce(t *testing.T) {
	w := newWorld(t)
	saved := w.save(Writing{Key: "k", User: "u1", Text: "one"})
	errs, got := make([]error, 4), make([]Committed, 4)
	var all sync.WaitGroup
	for i := range errs {
		all.Go(func() {
			c := changing(string(rune('a'+i)), saved, strings.Repeat("x", i+1))
			for try := 0; try == 0 || (errors.Is(errs[i], commit.ErrConflict) && try < 20); try++ {
				got[i], errs[i] = w.intake.Change(t.Context(), commit.Nobody, c)
			}
		})
	}
	all.Wait()
	won := 0
	for i, err := range errs {
		switch {
		case err == nil:
			won++
			if version := versionOf(w.one("M#")); version != got[i].Version {
				t.Errorf("the message is of the version %s, and not %s", version, got[i].Version)
			}
		case !errors.Is(err, ErrNewer):
			t.Errorf("one gives %v", err)
		}
	}
	if row := w.one("M#"); won != 1 || numberOf(row[saves]) != 2 || row[rows.PK] == nil {
		t.Errorf("%d of them won, and it was saved %d times", won, numberOf(row[saves]))
	}
}
