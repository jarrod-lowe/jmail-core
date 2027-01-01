package searchindex

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// testdata/trial-codes.json has what extract_codes, in spikes/search/searchspike/codes.py, finds in made-up text, some of it
// chosen and some of it random. What was measured in the search trial is only true of the same codes.
func TestTheSameCodesAsInTheTrial(t *testing.T) {
	data, err := os.ReadFile("testdata/trial-codes.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Text, Codes string }
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 300 {
		t.Fatalf("there are only %d cases", len(cases))
	}
	for _, tt := range cases {
		if got := codesIn(tt.Text); got != tt.Codes {
			t.Errorf("%q gives\n%q\nnot\n%q", tt.Text, got, tt.Codes)
		}
	}
}

// What doesn't fit in a vector is cut anyway, and the function has little memory.
func TestNoMoreWordsThanFit(t *testing.T) {
	for name, got := range map[string]string{"codes": codesIn(manyWords("a%d-b")), "joined": joinedIn(manyWords("a%d.b")), "addresses": codesIn(manyWords("a%d@b.c"))} {
		if len(got) < maxMetadata || len(got) > maxMetadata+100 {
			t.Errorf("%s: there are %d bytes", name, len(got))
		}
	}
}

func TestJoinedWords(t *testing.T) {
	for text, want := range map[string]string{
		"":                                  "",
		"The Budget.xlsx of the year.":      "budget xlsx",
		"It's Sam’s, e.g. budget.xlsx, a.b": "it s sam e g budget xlsx a b",
		"no... and 'quoted' .gitignore":     "",
		"www.madeup.example/a.b":            "www madeup example a b",
		"café.été 3.5":                      "café été 3 5",
		"cafe\u0301.txt":                    "cafe\u0301 txt", // the accent is a character of its own
	} {
		if got := joinedIn(text); got != want {
			t.Errorf("%q gives %q, not %q", text, got, want)
		}
	}
}

// Anybody can send a message, and the longest must not take longer than its length accounts for.
func TestLongTextTakesNoLonger(t *testing.T) {
	for name, part := range map[string]string{
		"joined letters": "a-", "joined words": "a.", "addresses": "a@b.", "numbers": "$1,111", "dashes": "--", "pluses": "+a", "accents": "é-a",
	} {
		text := strings.Repeat(part, 1_000_000/len(part))
		start := time.Now()
		codesIn(text)
		joinedIn(text)
		if took := time.Since(start); took > 20*time.Second { // usually far less than one
			t.Errorf("%s: it took %v", name, took)
		}
	}
}
