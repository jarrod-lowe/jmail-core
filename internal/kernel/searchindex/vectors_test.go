package searchindex

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/titantest"
	"github.com/jarrod-lowe/jmail-core/internal/vectortest"
)

func who(role contract.Role, name, address string) contract.Participant {
	return contract.Participant{Role: role, Name: name, Address: contract.Address{Kind: "madeup", Value: address}}
}

func message() Message {
	return Message{
		ID: "m1", Type: "madeup", At: time.Date(2026, 12, 30, 0, 15, 0, 9e8, time.UTC), Subject: "Invoice INV-00042",
		Text: "See Budget.xlsx <now> & pay.\n> quoted",
		Participants: []contract.Participant{
			who(contract.RoleTo, "", "bob"), who(contract.RoleFrom, "Ann Sample", "ann"), who(contract.RoleCc, "", "cat"), who(contract.RoleBcc, "", "bob"),
		},
	}
}

// keys are those of n chunks and the subject, with a vector for each.
func keys(n int) (of []chunks.Chunk, vectors [][]float32) {
	for i := range n {
		of = append(of, chunks.Chunk{Key: fmt.Sprint(i)})
	}
	of = append(of, chunks.Chunk{Key: "subject"})
	for _, c := range of {
		vectors = append(vectors, titantest.Vector(c.Key))
	}
	return of, vectors
}

// put gives what AWS has after this, in an index for an account with this language.
func put(t *testing.T, language string, m Message, n int) (*vectortest.Vectors, map[string]vectortest.Vector) {
	t.Helper()
	fake := vectortest.New(t)
	client := s3vectors.NewFromConfig(fake.Config())
	if _, err := Ensure(t.Context(), client, "made-up-bucket", "a1", language); err != nil {
		t.Fatal(err)
	}
	of, vectors := keys(n)
	if err := Put(t.Context(), client, "made-up-bucket", "a1", language, m, of, vectors); err != nil {
		t.Fatal(err)
	}
	return fake, fake.Stored("a1-v1")
}

func TestWhatTheIndexHasOfAMessage(t *testing.T) {
	_, stored := put(t, "en", message(), 2)
	filters := vectortest.Object{
		"msg": "m1", "type": "madeup", "date": 1798589700.0, "from": []any{"madeup#ann"}, "to": []any{"madeup#bob", "madeup#cat"},
	}
	with := func(more vectortest.Object) vectortest.Object {
		all := maps.Clone(filters)
		maps.Copy(all, more)
		return all
	}
	want := map[string]vectortest.Object{
		"m1#0": with(vectortest.Object{
			"chunk": 0.0, "kind": "body", "subject": "Invoice INV-00042", "from_display": "Ann Sample",
			"body": message().Text, "body_exact": message().Text, "codes": "inv-00042 inv00042 inv 00042", "joined_words": "budget xlsx",
		}),
		"m1#1":       with(vectortest.Object{"chunk": 1.0, "kind": "body", "msg_subject": "Invoice INV-00042"}),
		"m1#subject": with(vectortest.Object{"chunk": 0.0, "kind": "subject", "msg_subject": "Invoice INV-00042"}),
	}
	if len(stored) != len(want) {
		t.Errorf("it has %d vectors", len(stored))
	}
	for key, metadata := range want {
		if !reflect.DeepEqual(stored[key].Metadata, metadata) {
			t.Errorf("%s has\n%v\nnot\n%v", key, stored[key].Metadata, metadata)
		}
		if _, chunk, _ := strings.Cut(key, "#"); !reflect.DeepEqual(stored[key].Data, titantest.Vector(chunk)) {
			t.Errorf("%s has the vector of another", key)
		}
	}
}

// The body would be there twice, and never searched as this.
func TestALanguageWithNoRulesHasOneBody(t *testing.T) {
	_, stored := put(t, "mi", message(), 1)
	metadata := stored["m1#0"].Metadata
	if metadata["body"] != nil || metadata["body_exact"] != message().Text {
		t.Errorf("it has %v", metadata)
	}
}

func TestAMessageThatSaysNothing(t *testing.T) {
	_, stored := put(t, "en", Message{ID: "m1", Type: "madeup"}, 1)
	want := vectortest.Object{"msg": "m1", "type": "madeup", "date": -62135596800.0, "chunk": 0.0, "kind": "body", "subject": "", "body": "", "body_exact": ""}
	if got := stored["m1#0"].Metadata; !reflect.DeepEqual(got, want) {
		t.Errorf("it has %v", got)
	}
}

// The stand-in refuses what is over AWS's limits, so this is about what is left.
func TestWhatIsTooLongIsCut(t *testing.T) {
	m := message()
	m.Subject = strings.Repeat("é", 1500)
	m.Participants = nil
	for i := range 500 {
		m.Participants = append(m.Participants, who(contract.RoleTo, "", fmt.Sprintf("%03d%s", i, strings.Repeat("t", 900))))
	}
	m.Participants = append(m.Participants, who(contract.RoleFrom, "", strings.Repeat("語", 1000)))
	for name, text := range map[string]string{
		"codes":  manyWords("a%d-b"),
		"joined": manyWords("a%d.b"),
		"quotes": strings.Repeat(`"\`, 400_000),
		"bodies": strings.Repeat("語", 300_000),
		"short":  "Short",
	} {
		t.Run(name, func(t *testing.T) {
			m.Text = text
			_, stored := put(t, "en", m, 2)
			for key, vector := range stored {
				from, to := vector.Metadata["from"].([]any), vector.Metadata["to"].([]any)
				if sender, _ := from[0].(string); len(from) != 1 || len(sender) > 2048 || !strings.HasPrefix(sender, "madeup#語") {
					t.Errorf("%s has the senders %q", key, from)
				}
				if len(to) < 30 || !strings.HasPrefix(to[0].(string), "madeup#000") {
					t.Errorf("%s has %d recipients", key, len(to))
				}
				if strings.Contains(fmt.Sprint(vector.Metadata), "\uFFFD") {
					t.Errorf("%s has part of a character", key)
				}
			}
			metadata := stored["m1#0"].Metadata
			codes, _ := metadata["codes"].(string)
			joined, _ := metadata["joined_words"].(string)
			body, _ := metadata["body"].(string)
			if metadata["body_exact"] != body || !strings.HasPrefix(text, body) {
				t.Error("the bodies aren't the start of the text")
			}
			for field, words := range map[string]struct{ has, all string }{
				"codes": {codes, codesIn(m.Subject + "\n" + text)}, "joined_words": {joined, joinedIn(m.Subject + "\n" + text)},
			} {
				if !strings.HasPrefix(words.all+" ", words.has+" ") || len(words.has) < min(len(words.all), leastWords)-20 {
					t.Errorf("%s has %d bytes, and not as whole words", field, len(words.has))
				}
			}
			if name != "quotes" && len(body) < min(len(text), 20_000) {
				t.Errorf("only %d bytes of the body are left", len(body))
			}
			if name == "short" && body != text {
				t.Errorf("the body is %q", body)
			}
		})
	}
}

func manyWords(format string) string {
	var words strings.Builder
	for i := range 50_000 {
		_, _ = fmt.Fprintf(&words, format+" ", i)
	}
	return words.String()
}

// A message that is found by its words is then all there.
func TestTheTextComesLast(t *testing.T) {
	fake, stored := put(t, "en", message(), 750)
	if len(stored) != 751 {
		t.Errorf("there are %d vectors", len(stored))
	}
	var sent []string
	for _, r := range fake.Requests() {
		if r.Operation != "PutVectors" {
			continue
		}
		if r.Index() != "a1-v1" || r.Body["vectorBucketName"] != "made-up-bucket" {
			t.Errorf("it stored vectors in %s", r.Index())
		}
		for _, v := range r.Body["vectors"].([]any) {
			sent = append(sent, v.(map[string]any)["key"].(string))
		}
	}
	if slices.Index(sent, "m1#0") != 750 {
		t.Errorf("the text isn't in the last of %d", len(sent))
	}
}

func TestRemove(t *testing.T) {
	fake, _ := put(t, "en", message(), 600)
	client := s3vectors.NewFromConfig(fake.Config())
	var old []string
	for i := 1; i < 700; i++ { // the last 100 aren't there
		old = append(old, fmt.Sprint(i))
	}
	if err := Remove(t.Context(), client, "made-up-bucket", "a1", "m1", old); err != nil {
		t.Fatal(err)
	}
	if left := slices.Sorted(maps.Keys(fake.Stored("a1-v1"))); !slices.Equal(left, []string{"m1#0", "m1#subject"}) {
		t.Errorf("there are still %q", left)
	}
	asked := fake.Asked("DeleteVectors")
	if err := Remove(t.Context(), client, "made-up-bucket", "a1", "m1", nil); err != nil || asked != 2 || fake.Asked("DeleteVectors") != asked {
		t.Errorf("it asked %d times, and for nothing it gives %v", asked, err)
	}
	if err := Remove(t.Context(), client, "made-up-bucket", "a2", "m1", old); err == nil || !strings.Contains(err.Error(), "NotFoundException") {
		t.Errorf("without an index, the error is %v", err)
	}
}

func TestAWSRefusesTheVectors(t *testing.T) {
	fake := vectortest.New(t)
	of, vectors := keys(1)
	client := s3vectors.NewFromConfig(fake.Config())
	err := Put(t.Context(), client, "made-up-bucket", "a1", "en", message(), of, vectors)
	if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "NotFoundException") {
		t.Errorf("the error is %v", err)
	}
	if err := Put(t.Context(), client, "made-up-bucket", "a1", "en", message(), of, vectors[:1]); err == nil {
		t.Error("there is no error for a chunk without a vector")
	}
}

func TestTheSizeIsThatOfTheJSON(t *testing.T) {
	value := map[string]any{"a": []string{"<é\n\"", "語"}, "b": 1}
	var data strings.Builder
	encoder := json.NewEncoder(&data)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil || size(value) != data.Len()-1 {
		t.Errorf("the size is %d, not %d", size(value), data.Len()-1)
	}
}
