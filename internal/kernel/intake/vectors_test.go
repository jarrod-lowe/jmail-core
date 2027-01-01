package intake

import (
	"encoding/json/v2"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// checkVectors fails unless the rows of the days say this, and the messages' own rows add up to the same.
func (w *world) checkVectors(want map[string]int64) {
	w.Helper()
	days := map[string]int64{}
	for _, item := range w.rows("VEC") {
		if text(item[rows.PK]) != "A#a1#VEC" {
			w.Error("a day's row has another key")
		}
		days[text(item[rows.SK])] = w.number(item["vectors"]).Int64()
	}
	messages := map[string]int64{}
	for _, item := range w.rows("M#") {
		at, err := time.Parse(time.RFC3339Nano, text(item["sortAt"]))
		w.must(err)
		messages[at.UTC().Format(time.DateOnly)] += w.number(item["vectors"]).Int64()
	}
	if !maps.Equal(days, want) || !maps.Equal(messages, want) {
		w.Errorf("the days have %v vectors, and the messages %v, not %v", days, messages, want)
	}
}

// The day is the one in UTC, whatever time zone the message's own time has.
func TestTheVectorsOfEachDay(t *testing.T) {
	w := newWorld(t)
	want := map[string]int64{}
	for _, one := range []struct {
		key, at, day, subject string
		paragraphs            int
	}{
		{"empty", "2026-12-31T23:59:59Z", "2026-12-31", "", 0},
		{"subject", "2026-12-31T00:00:00Z", "2026-12-31", "Made up", 1},
		{"zone", "2027-01-01T12:59:59+13:00", "2026-12-31", "Made up", 1},
		{"long", "2027-01-01T13:00:00+13:00", "2027-01-01", "Made up", 9},
	} {
		content := contract.Content{ContractVersion: 1, Display: contract.Display{Text: "Made up"}, Text: contract.Text{
			Subject: one.subject, Body: strings.Repeat(strings.Repeat("made up ", 300)+"\n\n", one.paragraphs), Full: "Made up",
		}}
		data, err := json.Marshal(content)
		w.must(err)
		m := newMessage(t)
		m.files, m.envelope.Files = nil, nil
		m.content(zipped(t, string(data)))
		m.envelope.DedupeKey, m.envelope.Threading.Own = one.key, one.key
		m.envelope.SortAt, err = time.Parse(time.RFC3339, one.at)
		w.must(err)
		w.upload(m)
		w.commit(m)
		count := int64(len(chunks.Of(m.envelope, content)))
		if one.key == "empty" && count != 1 || one.key == "subject" && count != 2 || one.key == "long" && count < 4 {
			t.Fatalf("%s has %d vectors, so the test isn't testing it", one.key, count)
		}
		want[one.day] += count
		w.checkVectors(want)
	}
}

// Messages from before they were counted have no count, and another delivery gives them none.
func TestAMessageFromBeforeVectorsWereCounted(t *testing.T) {
	w := newWorld(t)
	m := newMessage(t)
	w.upload(m)
	w.commit(m)
	day, message := w.one("VEC"), w.one("M#")
	delete(message, "vectors")
	w.put(message)
	m.envelope.DeliveryID = "d2"
	w.commit(m)
	same(t, "the day", w.one("VEC"), day)
	if w.one("M#")["vectors"] != nil {
		t.Error("the message has a count, which its day doesn't")
	}
}
