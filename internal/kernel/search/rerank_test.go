package search

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/titantest"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
)

// prefer makes the model like the texts with these words, the first the most.
func (w *world) prefer(words ...string) {
	w.model.Score = func(text string) float64 {
		for i, word := range words {
			if strings.Contains(text, word) {
				return 1 / float64(i+2)
			}
		}
		return 0
	}
}

func is(reranked *bool, want bool) bool { return reranked != nil && *reranked == want }

// A thread is where the best of its messages is after that, and its messages are in the new order too.
func TestTheModelPutsMessagesInOrder(t *testing.T) {
	for name, wanted := range map[string]Wanted{"any": {}, "named": {Places: []string{"inbox"}}} {
		w := newWorld(t)
		first, firstThread := w.store()
		second, secondThread := w.store()
		third := threadstest.ID(1)
		w.Copy(first, third, firstThread, threadstest.At)
		trash, trashThread := w.store()
		w.move(trashThread, "trash")
		w.index(trash, "in the trash", roof, 0.95)
		w.index(first, "apples", roof, 0.9)
		w.index(second, "pears", roof, 0.8)
		w.index(third, "plums", roof, 0.7)
		w.prefer("plums", "pears", "apples")
		found, log, err := w.runAll(roof, searchindex.Filter{}, wanted)
		want := []string{firstThread + " M " + third + "," + first, secondThread + " M " + second}
		if err != nil || log != "" || !is(found.Reranked, true) || !reflect.DeepEqual(shown(found), want) {
			t.Errorf("%s: it found %v, with the error %v, and logged %s", name, shown(found), err, log)
		}
		asked := w.model.Requests()
		if len(asked) != 1 || asked[0].Query != roof || len(asked[0].Documents) != 3 || !strings.HasPrefix(asked[0].Documents[0], "Subject: ") ||
			strings.Contains(fmt.Sprint(asked), "in the trash") {
			t.Errorf("%s: it asked the model %+v", name, asked)
		}
	}
}

func TestWhatIsNotForTheModel(t *testing.T) {
	for name, c := range map[string]struct {
		text     string
		messages int
		filter   searchindex.Filter
	}{
		"a code": {text: "INV-00042", messages: 2}, "a phrase": {text: `"roof"`, messages: 2}, "one message": {text: roof, messages: 1},
		"nothing": {text: roof}, "a list": {filter: senders("sam")},
	} {
		w := newWorld(t)
		for range c.messages {
			message, _ := w.store()
			w.index(message, "roof INV-00042", c.text, 0.9)
		}
		if name == "a list" {
			w.storeFrom(threadstest.At, "sam")
			w.storeFrom(threadstest.At, "sam")
			c.messages = 2
		}
		found, log, err := w.runWith(c.text, c.filter)
		if err != nil || log != "" || found.Reranked != nil || len(found.Threads) != c.messages || len(w.model.Requests()) != 0 || w.vectors.Asked("GetVectors") != 0 {
			t.Errorf("%s: it found %v, with the error %v, and asked %d times", name, shown(found), err, len(w.model.Requests()))
		}
	}
}

func TestASearchWithoutReranking(t *testing.T) {
	for name, c := range map[string]struct {
		fail func(*world)
		said string
	}{
		"refused": {func(w *world) { w.model.Refuse = "AccessDeniedException" }, "AccessDeniedException"},
		"slow":    {func(w *world) { w.model.Wait = func(r *http.Request) { <-r.Context().Done() } }, "no time left"},
		"no texts": {func(w *world) {
			w.vectors.Refuse = func(r vectortest.Request) string {
				if r.Operation == "GetVectors" {
					return "InternalServerException"
				}
				return ""
			}
		}, "InternalServerException"},
	} {
		w := newWorld(t)
		first, firstThread := w.store()
		second, secondThread := w.store()
		w.index(first, "apples", roof, 0.9)
		w.index(second, "pears", roof, 0.8)
		w.prefer("pears")
		c.fail(w)
		found, log, err := w.run(roof)
		want := []string{firstThread + " M " + first, secondThread + " M " + second}
		if err != nil || !is(found.Reranked, false) || !found.ByMeaning || !reflect.DeepEqual(shown(found), want) {
			t.Errorf("%s: it found %v, with the error %v", name, shown(found), err)
		}
		if !strings.Contains(log, "a search isn't reranked") || !strings.Contains(log, c.said) {
			t.Errorf("%s: it logged %s", name, log)
		}
	}
}

// One can be taken out of the index after it was found.
func TestAMessageWithNoTextComesAfterTheOthers(t *testing.T) {
	w := newWorld(t)
	bare, bareThread := w.store()
	first, firstThread := w.store()
	second, secondThread := w.store()
	if err := searchindex.Put(t.Context(), w.search.Index.Client, "made-up-bucket", "a1", "en", searchindex.Message{ID: bare, Type: "madeup", At: threadstest.At},
		[]chunks.Chunk{{Key: "7"}}, [][]float32{titantest.Near(roof, "bare", 0.95)}); err != nil {
		t.Fatal(err)
	}
	w.index(first, "apples", roof, 0.9)
	w.index(second, "pears", roof, 0.8)
	w.prefer("pears")
	found, _, err := w.run(roof)
	want := []string{secondThread + " M " + second, firstThread + " M " + first, bareThread + " M " + bare}
	if err != nil || !is(found.Reranked, true) || !reflect.DeepEqual(shown(found), want) {
		t.Errorf("it found %v, with the error %v", shown(found), err)
	}
}

// The model gets 50 messages that can be shown, and those after them stay behind, in the order that they had.
func TestOnlyTheBestAreSent(t *testing.T) {
	w := newWorld(t)
	first, thread := w.store()
	trash, trashThread := w.store()
	w.move(trashThread, "trash")
	for i := range 70 {
		id := threadstest.ID(i)
		if i < 10 {
			w.Copy(trash, id, trashThread, threadstest.At)
		} else {
			w.Copy(first, id, thread, threadstest.At)
		}
		if i == 69 { // the last is in a thread of its own
			_, last := w.store()
			w.Change(id, func(row rows.Item) { row["thread"] = rows.Text(last) })
		}
		w.index(id, fmt.Sprintf("number%02d", i), roof, 0.95-float64(i)/200)
	}
	w.prefer("number69", "number59", "number10")
	found, _, err := w.run(roof)
	if err != nil || len(found.Threads) != 2 || found.Threads[0].ID != thread || found.Threads[1].Messages[0] != threadstest.ID(69) ||
		!reflect.DeepEqual(found.Threads[0].Messages[:3], []string{threadstest.ID(59), threadstest.ID(10), threadstest.ID(11)}) {
		t.Errorf("it found %v, with the error %v", shown(found), err)
	}
	if sent := w.model.Requests()[0].Documents; len(sent) != 50 || !strings.Contains(sent[0], "number10") || !strings.Contains(sent[49], "number59") {
		t.Errorf("it sent %d texts", len(sent))
	}
}
