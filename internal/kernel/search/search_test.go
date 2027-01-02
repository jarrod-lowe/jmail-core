package search

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads/threadstest"
	"github.com/jarrod-lowe/jmail-core/internal/reranktest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/titantest"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
)

// What Python's is_lookup says of each text, so that the two agree.
func TestIsLookup(t *testing.T) {
	data, err := os.ReadFile("testdata/lookups.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text   string
		Lookup bool
	}
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("there are %d cases, and the error %v", len(cases), err)
	}
	for _, c := range cases {
		if got := isLookup(c.Text); got != c.Lookup {
			t.Errorf("%q: it is %v", c.Text, got)
		}
	}
}

func ids(found []searchindex.Found) string {
	var all []string
	for _, f := range found {
		all = append(all, f.Message)
	}
	return strings.Join(all, " ")
}

func TestMerge(t *testing.T) {
	list := func(ids string, words bool) (all []searchindex.Found) {
		for id := range strings.FieldsSeq(ids) {
			all = append(all, searchindex.Found{Message: id, Words: words, Meaning: !words})
		}
		return all
	}
	// What the trial's wrrf gives with k = 1 and a vector weight of 0.7.
	for _, c := range []struct{ words, meaning, want string }{
		{"", "", ""}, {"a b", "", "a b"}, {"", "a b", "a b"},
		{"a b", "c d", "c d a b"},                     // 0.35, 0.23, 0.15 and 0.1
		{"a b", "c b a", "c b a"},                     // 0.35, 0.33 and 0.325
		{"w", "a b c d", "a b c w d"},                 // 0.175, 0.15 and 0.14
		{"z", "1 2 3 4 5 6", "1 2 3 z 4 5 6"},         // the same
		{"x y", "1 2 3 4 5 6 7", "1 2 3 x 4 5 6 y 7"}, // y and 6 both have 0.1
	} {
		if got := ids(merge(list(c.words, true), list(c.meaning, false))); got != c.want {
			t.Errorf("%q and %q make %q, not %q", c.words, c.meaning, got, c.want)
		}
	}
	both := merge(list("a", true), list("a b", false))
	if want := []searchindex.Found{{Message: "a", Words: true, Meaning: true}, {Message: "b", Meaning: true}}; !reflect.DeepEqual(both, want) {
		t.Errorf("it gives %+v", both)
	}
}

// world is an account with messages and its search index.
type world struct {
	*threadstest.World
	t       *testing.T
	vectors *vectortest.Vectors
	titan   *titantest.Titan
	model   *reranktest.Reranker // which leaves the order as it is, unless a test says otherwise
	search  Search
	days    map[string]int64 // the vectors that from put in, by day
}

func newWorld(t *testing.T) *world {
	w := &world{threadstest.New(t, "a1"), t, vectortest.New(t), titantest.New(t), reranktest.New(t), Search{}, map[string]int64{}}
	w.search = Search{
		Account: "a1", Table: threadstest.Table, Model: titantest.Model, Rows: dynamodb.NewFromConfig(w.Config),
		Models:      bedrockruntime.NewFromConfig(w.titan.Config()),
		RerankModel: reranktest.Model, Reranker: bedrockruntime.NewFromConfig(w.model.Config()),
		Index: searchindex.Searcher{Client: s3vectors.NewFromConfig(w.vectors.Config()), Bucket: "made-up-bucket", Account: "a1", Language: "en"},
	}
	if _, err := searchindex.Ensure(t.Context(), w.search.Index.Client, "made-up-bucket", "a1", "en"); err != nil {
		t.Fatal(err)
	}
	return w
}

// index puts a message in the index, with a vector for each of these, which say how near it is to what the text means. 1 is
// the same.
func (w *world) index(message, says, text string, near ...float64) {
	w.t.Helper()
	var of []chunks.Chunk
	var vectors [][]float32
	for i, n := range near {
		of = append(of, chunks.Chunk{Key: fmt.Sprint(i)})
		vectors = append(vectors, titantest.Near(text, fmt.Sprint(message, i), n))
	}
	if err := searchindex.Put(w.t.Context(), w.search.Index.Client, "made-up-bucket", "a1", "en",
		searchindex.Message{ID: message, Type: "madeup", At: threadstest.At, Text: says}, of, vectors); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) store() (message, thread string) {
	w.t.Helper()
	stored := w.Store(contract.Content{}, nil)
	return stored.MessageID, stored.ThreadID
}

// run gives what was found, and what was logged. Nothing of what was looked for may be in the log or the error.
func (w *world) run(text string) (Found, string, error) {
	w.t.Helper()
	return w.runWith(text, searchindex.Filter{})
}

func (w *world) runWith(text string, filter searchindex.Filter) (Found, string, error) {
	w.t.Helper()
	return w.runAll(text, filter, Wanted{})
}

func (w *world) runAll(text string, filter searchindex.Filter, wanted Wanted) (Found, string, error) {
	w.t.Helper()
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	defer slog.SetDefault(was)
	found, err := w.search.Run(w.t.Context(), text, filter, wanted)
	if said := log.String() + fmt.Sprint(err); strings.Contains(said, "secret") || text != "" && strings.Contains(said, text) || strings.Contains(said, "@madeup") {
		w.t.Errorf("it gives away what it shouldn't: %s", said)
	}
	return found, log.String(), err
}

func shown(found Found) (all []string) {
	for _, t := range found.Threads {
		by := ""
		if t.Words {
			by += "W"
		}
		if t.Meaning {
			by += "M"
		}
		all = append(all, t.ID+" "+by+" "+strings.Join(t.Messages, ","))
	}
	return all
}

const roof = "quote for the roof"

func TestASearchByWordsAndMeaning(t *testing.T) {
	w := newWorld(t)
	words, wordsThread := w.store()
	near, nearThread := w.store()
	both, bothThread := w.store()
	w.index(words, "a quote for roof", roof, 0) // the furthest, and the only one with so many of the words
	w.index(near, "tiles", roof, 0.2, 0.9)      // its second chunk is the nearest of all
	w.index(both, "roof", roof, 0.6)
	found, log, err := w.run(roof)
	want := []string{nearThread + " M " + near, bothThread + " WM " + both, wordsThread + " WM " + words}
	if err != nil || !found.ByMeaning || log != "" || !reflect.DeepEqual(shown(found), want) {
		t.Errorf("it found %v, by meaning: %v, with the error %v, and logged %s", shown(found), found.ByMeaning, err, log)
	}
	if found.Threads[0].Subject != "Made up" || found.Threads[0].Place != "inbox" {
		t.Errorf("the thread is %+v", found.Threads[0])
	}
	asked := 0
	for _, r := range w.vectors.Requests() {
		if r.Operation != "QueryVectors" {
			continue
		}
		asked++
		if texts, _ := r.Body["queryTexts"].([]any); texts != nil && (r.Body["topK"] != 100.0 || r.Body["queryVector"] != nil || len(texts) != 6) {
			t.Errorf("by words it asks for %v", r.Body)
		} else if texts == nil && r.Body["topK"] != 300.0 {
			t.Errorf("by meaning it asks for %v", r.Body["topK"])
		}
	}
	if texts := w.titan.Texts(); asked != 2 || !slices.Equal(texts, []string{roof}) {
		t.Errorf("there are %d searches, and the vectors of %q", asked, texts)
	}
}

func TestALookupIsOneSearch(t *testing.T) {
	w := newWorld(t)
	code, codeThread := w.store()
	other, otherThread := w.store()
	w.index(code, "Your order INV-00042", "INV-00042", 0.5)
	w.index(other, "nothing", "INV-00042", 0.1)
	before := len(w.vectors.Requests())
	found, _, err := w.run("INV-00042")
	if want := []string{codeThread + " WM " + code, otherThread + " M " + other}; err != nil || !found.ByMeaning || !reflect.DeepEqual(shown(found), want) {
		t.Errorf("it found %v, with the error %v", shown(found), err)
	}
	asked := w.vectors.Requests()[before:]
	if len(asked) != 1 || asked[0].Body["topK"] != 50.0 || asked[0].Body["queryVector"] == nil || asked[0].Body["queryTexts"] == nil {
		t.Errorf("there are %d searches", len(asked))
	}
}

func TestASearchWithoutTheModel(t *testing.T) {
	for _, text := range []string{roof, `"roof"`} {
		w := newWorld(t)
		message, thread := w.store()
		far, _ := w.store()
		w.index(message, "roof", text, 0)
		w.index(far, "tiles", text, 1)
		w.titan.Refuse = func(string) string { return "ThrottlingException" }
		found, log, err := w.run(text)
		if want := []string{thread + " W " + message}; err != nil || found.ByMeaning || !reflect.DeepEqual(shown(found), want) {
			t.Errorf("%s: it found %v, by meaning: %v, with the error %v", text, shown(found), found.ByMeaning, err)
		}
		if !strings.Contains(log, "a search is by words alone") || !strings.Contains(log, "ThrottlingException") {
			t.Errorf("it logged %s", log)
		}
	}
}

func TestASearchThatFails(t *testing.T) {
	for _, text := range []string{roof, `"roof"`} {
		for name, fail := range map[string]func(*world){
			"the index": func(w *world) {
				w.vectors.Refuse = func(r vectortest.Request) string { return "AccessDeniedException" }
			},
			"only by meaning": func(w *world) {
				w.vectors.Refuse = func(r vectortest.Request) string {
					if r.Body["queryVector"] != nil {
						return "AccessDeniedException"
					}
					return ""
				}
			},
			"a broken thread": func(w *world) {
				message, thread := w.store()
				w.index(message, "roof", text, 1)
				w.Put(rows.Item{rows.PK: rows.Text(rows.ThreadPartition("a1", thread)), rows.SK: rows.Text("META")})
			},
		} {
			w := newWorld(t)
			fail(w)
			if found, _, err := w.run(text); err == nil {
				t.Errorf("%s: there is no error, and it found %v", name, shown(found))
			}
		}
	}
}

func TestAnAccountWithNoIndex(t *testing.T) {
	w := newWorld(t)
	w.vectors.Delete("a1-v1")
	for _, text := range []string{roof, `"roof"`} {
		if found, _, err := w.run(text); err != nil || len(found.Threads) != 0 || !found.ByMeaning {
			t.Errorf("it found %v, with the error %v", shown(found), err)
		}
	}
}

// The index has messages in trash and spam, and may still have some that are gone.
func TestWhatIsLeftOut(t *testing.T) {
	w := newWorld(t)
	inbox, inboxThread := w.store()
	w.index(inbox, "roof", roof, 0.1)
	for _, place := range []string{"trash", "spam", ""} {
		message, thread := w.store()
		w.index(message, roof, roof, 1)
		if place == "" {
			w.Remove(rows.ThreadKey("a1", thread))
			continue
		}
		w.move(thread, place)
	}
	gone, _ := w.store()
	w.index(gone, roof, roof, 1)
	w.Remove(rows.MessageKey("a1", gone))
	found, _, err := w.run(roof)
	if want := []string{inboxThread + " WM " + inbox}; err != nil || !reflect.DeepEqual(shown(found), want) {
		t.Errorf("it found %v, with the error %v", shown(found), err)
	}
}

func (w *world) move(thread, place string) {
	w.t.Helper()
	found, err := rows.ReadBatch(w.t.Context(), w.search.Rows, threadstest.Table, []rows.Item{rows.ThreadKey("a1", thread)}, nil)
	if err != nil || len(found) != 1 {
		w.t.Fatalf("there are %d threads, and the error %v", len(found), err)
	}
	on := found[0]["labels"].(*types.AttributeValueMemberM).Value
	on[place] = on["inbox"]
	delete(on, "inbox")
	w.Put(found[0])
}

// A thread is where its best message is, and was found in all the ways that its messages were.
func TestTheMessagesOfAThread(t *testing.T) {
	w := newWorld(t)
	first, thread := w.store()
	var want []string
	for i := range 12 {
		id := threadstest.ID(i)
		w.Copy(first, id, thread, threadstest.At)
		w.index(id, "tiles", roof, 0.9-float64(i)/20)
		want = append(want, id)
	}
	other, otherThread := w.store()
	w.index(other, "tiles", roof, 0.87)
	found, _, err := w.run(roof)
	wanted := []string{thread + " M " + strings.Join(want[:10], ","), otherThread + " M " + other}
	if err != nil || !reflect.DeepEqual(shown(found), wanted) {
		t.Errorf("it found %v, with the error %v", shown(found), err)
	}
}

func TestNoMoreThanFiftyThreads(t *testing.T) {
	w := newWorld(t)
	message, _ := w.store()
	found, err := rows.ReadBatch(t.Context(), w.search.Rows, threadstest.Table, []rows.Item{rows.MessageKey("a1", message)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	row, thread := found[0], text(found[0]["thread"])
	if found, err = rows.ReadBatch(t.Context(), w.search.Rows, threadstest.Table, []rows.Item{rows.ThreadKey("a1", thread)}, nil); err != nil {
		t.Fatal(err)
	}
	for i := range 130 { // more messages than one read takes, and more vectors than a page has
		id := threadstest.ID(i)
		row[rows.PK], row["thread"] = rows.Text(rows.MessagePartition("a1", id)), rows.Text(id)
		w.Put(row)
		found[0][rows.PK] = rows.Text(rows.ThreadPartition("a1", id))
		w.Put(found[0])
		w.index(id, "tiles", roof, 0.95-float64(i)/200)
	}
	got, _, err := w.run(roof)
	if err != nil || len(got.Threads) != 50 || got.Threads[0].ID != threadstest.ID(0) || got.Threads[49].ID != threadstest.ID(49) {
		t.Errorf("it found %d, with the error %v", len(got.Threads), err)
	}
}
