package smoke_test

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
)

// These are the tests of the proof itself, which need no environment.

func TestProofCases(t *testing.T) {
	trial, own := trialCases(t), meaningCases(t)
	kinds, always, ids, forms := map[string]int{}, map[string]int{}, map[string]bool{}, map[string]int{}
	for _, c := range append(own, trial...) {
		kinds[c.kind]++
		ids[c.message()] = true
		if c.always {
			always[c.kind]++
		}
		if c.kind == "codes" {
			forms[codeForm(c.question)]++
		}
		if c.question == "" || c.text == "" || c.subject == "" || c.from == "" || c.to == "" || !strings.Contains(c.address, "@example.") {
			t.Errorf("%s isn't whole, or has an address that could be real", c.id)
		}
		if c.shared != "" && !c.has(c.shared) {
			t.Errorf("%s doesn't have its own word", c.id)
		}
	}
	if want := map[string]int{"codes": 42, "address": 30, "non_english": 18, "stemming": 10, meaningKind: 30}; !maps.Equal(kinds, want) {
		t.Errorf("the kinds are %v", kinds)
	}
	if want := map[string]int{"codes": 1, "address": 1, "non_english": 1, "stemming": 1, meaningKind: 3}; !maps.Equal(always, want) {
		t.Errorf("each deployment asks %v", always)
	}
	if len(ids) != 130 || len(forms) != 7 {
		t.Errorf("there are %d messages, and %d forms of codes", len(ids), len(forms))
	}
	for _, c := range append(own, trial...) { // storeAll looks for all that it says
		if n := len([]rune(c.subject + " " + c.text)); n > 1000 {
			t.Errorf("%s has %d characters, which is more than a search takes", c.id, n)
		}
	}
}

// Else it would be found by its words.
func TestProofMeaningHasOtherWords(t *testing.T) {
	small := strings.Fields("after been from have into more that their them then they this until were what when where which while with your will")
	words := func(text string) []string {
		all := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) })
		return slices.DeleteFunc(all, func(w string) bool { return len(w) < 4 || slices.Contains(small, w) })
	}
	for _, c := range meaningCases(t) {
		for _, asked := range words(c.question) {
			for _, said := range words(c.from + " " + c.subject + " " + c.text) {
				if n := min(len(asked), len(said), 5); asked[:n] == said[:n] { // or another form of the word
					t.Errorf("%s: %q in the question is like %q in the message", c.id, asked, said)
				}
			}
		}
		if strings.ContainsFunc(c.question, unicode.IsDigit) || strings.ContainsAny(c.question, `"@`) {
			t.Errorf("%s: its question is a lookup", c.id)
		}
	}
}

func TestProofPlaceOf(t *testing.T) {
	type result = struct {
		Thread   listedThread `json:"thread"`
		Messages []string     `json:"messages"`
		FoundBy  []string     `json:"foundBy"`
	}
	one := proofCase{id: "1", kind: "stemming", shared: "invoice", text: "An invoice"}
	two := proofCase{id: "2", kind: "stemming", shared: "invoice", text: "Your Invoice"}
	code := proofCase{id: "3", kind: "codes", text: "B-213"}
	mean := proofCase{id: "4", kind: meaningKind, text: "Made up"}
	all := []proofCase{one, two, code, mean}
	found := func(by string, cases ...proofCase) searchResults {
		var r searchResults
		for _, c := range cases {
			r.Results = append(r.Results, result{Messages: []string{"other", c.message()}, FoundBy: []string{by}})
		}
		return r
	}
	for name, test := range map[string]struct {
		ask  proofCase
		got  searchResults
		want int
	}{
		"nothing":                     {one, searchResults{}, 0},
		"another with the same word":  {one, found("words", code, two), 2},
		"only its own":                {code, found("words", two, one), 0},
		"by meaning, where words are": {code, found("meaning", code), 0},
		"by meaning":                  {mean, found("meaning", one, two, mean), 3},
		"the tenth":                   {mean, found("words", one, one, one, one, one, one, one, one, one, mean), 10},
		"the eleventh":                {mean, found("words", one, one, one, one, one, one, one, one, one, one, mean), 0},
	} {
		if got := placeOf(test.ask, all, test.got); got != test.want {
			t.Errorf("%s: the place is %d, not %d", name, got, test.want)
		}
	}
	want := map[string]proofScore{"stemming": {asked: 2, first: 1, found: 1}, "codes": {asked: 1, found: 1}, meaningKind: {asked: 1}}
	if got := scores(all, []int{1, 0, 4, 0}); !maps.Equal(got, want) {
		t.Errorf("the scores are %v", got)
	}
}

func TestManyMessages(t *testing.T) {
	all := append(manyFillers(), manyNeedles()...)
	ids, days, senders, labelled := map[string]bool{}, map[string]int{}, map[string]int{}, 0
	for _, m := range all {
		ids[m.message()] = true
		days[m.at.Format(time.DateOnly)]++
		senders[m.sender]++
		if m.labelled {
			labelled++
		}
		if m.subject == "" || m.text == "" || m.at.Before(manyStart) {
			t.Errorf("%s isn't whole, or is too old", m.id)
		}
	}
	if len(ids) != len(all) || 2*len(all) <= 3000 || len(days) != manyDays || labelled < 45 || labelled > 60 || senders["busy"] < 500 {
		t.Errorf("of %d messages, %d have their own ID. They are on %d days, %d have the label, and the busiest sender has %d",
			len(all), len(ids), len(days), labelled, senders["busy"])
	}
	last := 0
	for _, m := range all {
		if !m.at.Before(manyStart.AddDate(0, 0, 45)) {
			last++
		}
	}
	if last <= 400 || last > 500 {
		t.Errorf("the last days have %d, which isn't nearly as many as a search names", last)
	}
	most := slices.Max(slices.Collect(maps.Values(days)))
	if most < 150 || most > 250 {
		t.Errorf("the busiest day has %d", most)
	}
}
