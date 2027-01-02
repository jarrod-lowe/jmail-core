package chunks

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jarrod-lowe/jmail-core/contract"
)

func bodies(body string) []string {
	var texts []string
	for _, c := range Of(contract.Envelope{}, contract.Content{Text: contract.Text{Body: body}}) {
		texts = append(texts, c.Text)
	}
	return texts
}

// What was measured in the search trial is only true of chunks like its own. testdata/trial.json has what its
// body_chunks, in spikes/search/searchspike/chunks.py, made of made-up text, where the rules are still the same. If this
// fails, the change needs a new index for every account, and its vectors counted again.
func TestTheSameAsInTheTrial(t *testing.T) {
	data, err := os.ReadFile("testdata/trial.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Text string
		Want       []string
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tt := range cases {
		t.Run(tt.Name, func(t *testing.T) {
			got := bodies(tt.Text)
			if len(got) != len(tt.Want) {
				t.Fatalf("got %d chunks, not %d", len(got), len(tt.Want))
			}
			for i := range got {
				if got[i] != tt.Want[i] {
					t.Errorf("chunk %d is\n%s\nnot\n%s", i, got[i], tt.Want[i])
				}
			}
		})
	}
}

func TestEveryChunkSaysWhatTheMessageIs(t *testing.T) {
	who := func(role contract.Role, name, address string) contract.Participant {
		return contract.Participant{Role: role, Name: name, Address: contract.Address{Kind: "madeup", Value: address}}
	}
	many := []contract.Participant{who(contract.RoleFrom, "", "ann")}
	for i := range 1000 {
		many = append(many, who(contract.RoleTo, "Somebody", "to"+strconv.Itoa(i)))
	}
	long := strings.Repeat("x", 3999)
	for name, tt := range map[string]struct {
		participants  []contract.Participant
		subject, body string
		want          []Chunk
	}{
		"nothing": {want: []Chunk{{"0", ""}}},
		"all of it": {
			participants: []contract.Participant{
				who(contract.RoleTo, "Bob", "bob"), who(contract.RoleFrom, "Ann", "ann"), who(contract.RoleFrom, "Al", "al"),
				who(contract.RoleCc, "", "cy"), who(contract.RoleBcc, "", "di"),
			},
			subject: " The boat ", body: "Hello",
			want: []Chunk{{"0", "Subject: The boat\nFrom: Ann <ann>\nTo: bob, cy, di\n\nHello"}, {"subject", "The boat"}},
		},
		"no words": {subject: "Hi", body: " \n\n", want: []Chunk{{"0", "Subject: Hi\n\n"}, {"subject", "Hi"}}},
		"two chunks": {
			participants: many[:1], body: long + "\n\nbb",
			want: []Chunk{{"0", "From: ann\n\n" + long}, {"1", "From: ann\n\nbb"}},
		},
		"many recipients": {
			participants: many, body: "Hello",
			want: []Chunk{{"0", "From: ann\nTo: to0, to1, to2, to3, to4, to5, to6, to7, to8, to9\n\nHello"}},
		},
		"a long subject": {
			subject: strings.Repeat("é", 5000), body: "Hello",
			want: []Chunk{
				{"0", "Subject: " + strings.Repeat("é", 1000) + "\n\nHello"}, {"subject", strings.Repeat("é", 1000)},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := Of(contract.Envelope{Participants: tt.participants},
				contract.Content{Text: contract.Text{Subject: tt.subject, Body: tt.body, Full: "not this"}})
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, not %q", got, tt.want)
			}
		})
	}
}

func TestBodies(t *testing.T) {
	of := func(length int) string { return strings.Repeat("x", length) }
	sentence := "X" + of(97) + ". " // 100 characters
	for name, tt := range map[string]struct {
		body string
		want []string
	}{
		// The type has taken out what is quoted. What is still there is meant to be, such as what was forwarded.
		"what looks quoted": {
			body: "See below\n\nFrom: Ann\nTo: Bob\n\n> Hello\n\nOn Monday Bob wrote:\n--\nBye <b>now</b>",
			want: []string{"See below\n\nFrom: Ann\nTo: Bob\n\n> Hello\n\nOn Monday Bob wrote:\n--\nBye <b>now</b>"},
		},
		"blank lines and dividers": {body: "a\r\n\r\nb\n \t\nc\n\n---\n\nd\n***\n\n\ne", want: []string{"a\n\nb\n\nc\n\nd\n\ne"}},
		// The trial put the overlap before a paragraph that then didn't fit.
		"no room for all of the overlap": {
			body: strings.Join([]string{of(1900), of(1800), "a", of(3000)}, "\n\n"),
			want: []string{of(1900) + "\n\n" + of(1800) + "\n\na", "a\n\n" + of(3000)},
		},
		"no room for any":   {body: "a\n\nb\n\nc\n\n" + of(4000), want: []string{"a\n\nb\n\nc", of(4000)}},
		"ends of sentences": {body: strings.Repeat(sentence, 50), want: []string{strings.TrimSpace(strings.Repeat(sentence, 39)), strings.TrimSpace(strings.Repeat(sentence, 11))}},
		"ends of lines":     {body: strings.Repeat(of(99)+"\n", 41), want: []string{strings.TrimSpace(strings.Repeat(of(99)+"\n", 39)), of(99) + "\n" + of(99)}},
		"ends of words":     {body: of(3500) + " " + of(3999), want: []string{of(3500), of(3999)}},
		"no ends":           {body: strings.Repeat("語", 9000), want: []string{strings.Repeat("語", 4000), strings.Repeat("語", 4000), strings.Repeat("語", 1000)}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := bodies(tt.body); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, not %q", got, tt.want)
			}
		})
	}
}

// check finds what must be true of the chunks of any text.
func check(t *testing.T, body string) {
	t.Helper()
	got := bodies(body)
	if !slices.Equal(got, bodies(body)) {
		t.Error("the chunks aren't the same the second time")
	}
	whole := strings.Join(got, "\n\n")
	for i, chunk := range got {
		if length := utf8.RuneCountInString(strings.ReplaceAll(chunk, "\n\n", "")); length > maxLength {
			t.Errorf("chunk %d has %d characters", i, length)
		}
		if chunk == "" && len(got) > 1 {
			t.Errorf("chunk %d is empty", i)
		}
	}
	// Every word is still there, in its order. A word may have been cut, so it looks at the letters only.
	at := 0
	for _, r := range withoutDividers(withoutNoise(body)) {
		if unicode.IsSpace(r) {
			continue
		}
		found := strings.IndexRune(whole[at:], r)
		if found < 0 {
			t.Fatalf("lost %q", r)
		}
		at += found + utf8.RuneLen(r)
	}
}

func withoutDividers(text string) string {
	var kept []string
	for line := range strings.SplitSeq(text, "\n") {
		if l := strings.TrimSpace(line); l != "---" && l != "***" {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// Anybody can send these, so none may take long: with all its text given to the library at once, the one with brackets
// would take a minute, and many at the 1 MB that a message can have.
func TestOthers(t *testing.T) {
	of := func(keys ...string) (all []Chunk) {
		for _, key := range keys {
			all = append(all, Chunk{Key: key})
		}
		return all
	}
	for name, c := range map[string]struct {
		of   []Chunk
		most int64
		want []string
	}{
		"fewer now":          {of("0"), 3, []string{"1", "2", "subject"}},
		"with a subject":     {of("0", "subject"), 3, []string{"1", "2"}},
		"as many as it had":  {of("0", "1", "2"), 3, []string{"subject"}},
		"none that are more": {of("0", "1", "subject"), 1, nil},
	} {
		if got := Others(c.of, c.most); !slices.Equal(got, c.want) {
			t.Errorf("%s: it gives %q, and not %q", name, got, c.want)
		}
	}
}

func TestNothingTakesLong(t *testing.T) {
	for _, part := range []string{
		")", " x", "X. ", "x\n", "x\n\n", "x", "語。", "0", "v1", "https://", "\u0301", "a." + strings.Repeat(")", 990), "a." + strings.Repeat(" ", 990),
		strings.Repeat("x", 1300) + "\n\n", strings.Repeat("x", 3999) + "\n\ny\n\n",
	} {
		t.Run(fmt.Sprintf("%.10q", part), func(t *testing.T) {
			body := strings.Repeat(part, 300_000/len(part))
			start := time.Now()
			bodies(body)
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("it took %s", took)
			}
			check(t, strings.Repeat(part, 20_000/len(part)))
		})
	}
}

func FuzzOf(f *testing.F) {
	f.Add("Hello\n\n---\nhttps://madeup.example/a?b v1.2 語。", uint16(1))
	f.Add("a. \n\nb) ", uint16(3000))
	f.Fuzz(func(t *testing.T, part string, times uint16) {
		if !utf8.ValidString(part) || len(part)*int(times) > 100_000 {
			t.Skip()
		}
		check(t, strings.Repeat(part, int(times)))
	})
}
