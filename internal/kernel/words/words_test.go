package words

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/creating"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
)

func core(t *testing.T) Phrases {
	t.Helper()
	p, err := Core()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// None of them has a placeholder yet.
func TestCoresOwnPhrases(t *testing.T) {
	all := core(t)
	if len(all[english]) == 0 {
		t.Fatal("there is no English")
	}
	for language, phrases := range all {
		for name, text := range phrases {
			if err := contract.CheckPhrase(language, text, nil); err != nil {
				t.Errorf("%s in %s: %v", name, language, err)
			}
			if _, ok := all[english][name]; !ok {
				t.Errorf("%s is in %s, and not in English", name, language)
			}
		}
	}
}

// A client looks these up by the codes that the API's document has, which rdk makes the file from, and by those of the
// labels, the fields of a form, and the reasons that a type can't be created.
func TestEveryCodeHasAPhrase(t *testing.T) {
	raw, err := os.ReadFile("../../../rdk-managed/api/api/schemas.json")
	if err != nil {
		t.Fatal(err)
	}
	type codes struct {
		Enum []string `json:"enum"`
	}
	var schemas struct {
		Defs struct {
			Error struct {
				Properties struct {
					Error struct {
						Properties struct{ Kind codes }
					}
				}
			} `json:"schema.Error"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schemas); err != nil {
		t.Fatal(err)
	}
	var ids, tabs []string
	for _, l := range labels.BuiltIn {
		ids = append(ids, l.ID)
		if l.Tab != "" {
			tabs = append(tabs, l.Tab)
		}
	}
	var fields, reasons []string
	for _, name := range contract.FieldNames() {
		fields = append(fields, string(name))
	}
	for _, why := range creating.Reasons() {
		reasons = append(reasons, string(why))
	}
	for prefix, codes := range map[string][]string{
		"error.": schemas.Defs.Error.Properties.Error.Properties.Kind.Enum,
		"label.": ids,
		"tab.":   tabs,
		"field.": fields,
		"why.":   reasons,
	} {
		if len(codes) == 0 {
			t.Errorf("no code for %s was found", prefix)
		}
		for _, code := range codes {
			if core(t)[english][prefix+code] == "" {
				t.Errorf("there is no phrase %s", prefix+code)
			}
		}
	}
}

func TestGapsAreFilledPhraseByPhrase(t *testing.T) {
	some := Phrases{
		"en":         {"a": "a, en", "b": "b, en", "c": "c, en"},
		"pt":         {"a": "a, pt", "b": "b, pt"},
		"pt-BR":      {"a": "a, pt-BR"},
		"en-AU":      {"c": "c, en-AU"},
		"zh-Hant":    {"b": "b, zh-Hant"},
		"zh-Hant-TW": {"c": "c, zh-Hant-TW"},
		"es-419":     {"a": "a, es-419"},
		"es":         {"b": "b, es"},
	}
	for language, want := range map[string]string{
		"en": "a, en; b, en; c, en",
		"pt": "a, pt; b, pt; c, en",
		// Each phrase is from the nearest that has it.
		"pt-BR": "a, pt-BR; b, pt; c, en", "zh-Hant-TW": "a, en; b, zh-Hant; c, zh-Hant-TW", "es-419": "a, es-419; b, es; c, en",
		"en-AU": "a, en; b, en; c, en-AU",
		// A region that there are no words for.
		"pt-PT": "a, pt; b, pt; c, en", "es-005": "a, en; b, es; c, en", "zh-Hant-HK": "a, en; b, zh-Hant; c, en",
		// Only the region goes, so this is not the same script.
		"zh-Hans-CN": "a, en; b, en; c, en",
		// Capital letters make no difference.
		"PT-br": "a, pt-BR; b, pt; c, en", "EN": "a, en; b, en; c, en",
		// What a browser may add after the region, and what only looks like one.
		"pt-BR-u-nu-latn": "a, pt; b, pt; c, en", "pt-u-nu-latn": "a, en; b, en; c, en",
		"mi": "a, en; b, en; c, en", "mi-NZ": "a, en; b, en; c, en", "x": "a, en; b, en; c, en",
	} {
		got := In(some, language)
		if text := got["a"] + "; " + got["b"] + "; " + got["c"]; text != want || len(got) != 3 {
			t.Errorf("%s gives %q, not %q", language, text, want)
		}
	}
	if some["en"]["a"] != "a, en" {
		t.Error("it changed the words that it was given")
	}
}

func sample() All {
	return All{
		Core: Phrases{"en": {"a": "1"}, "mi": {"a": "2"}},
		Types: map[string]Phrases{
			"one": {"en": {"name": "3", "count": "4"}, "pt-BR": {"name": "5"}},
			"two": {"en": {"name": "6"}},
		},
	}
}

func version(t *testing.T, all All) string {
	t.Helper()
	v, err := all.Version()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTheVersionChangesWithAnyWord(t *testing.T) {
	was := version(t, sample())
	for range 20 { // the order of a map differs
		if again := version(t, sample()); again != was {
			t.Fatalf("the version of the same words is %s, and then %s", was, again)
		}
	}
	seen := map[string]string{was: "nothing"}
	for name, change := range map[string]func(*All){
		"a word of core":               func(a *All) { a.Core["en"]["a"] = "x" },
		"one in another language":      func(a *All) { a.Core["mi"]["a"] = "x" },
		"a new phrase":                 func(a *All) { a.Core["en"]["b"] = "x" },
		"a word of a type":             func(a *All) { a.Types["one"]["pt-BR"]["name"] = "x" },
		"a new type":                   func(a *All) { a.Types["three"] = Phrases{"en": {"name": "6"}} },
		"a type is gone":               func(a *All) { delete(a.Types, "two") },
		"two types with swapped words": func(a *All) { a.Types["one"], a.Types["two"] = a.Types["two"], a.Types["one"] },
		"a language is gone":           func(a *All) { delete(a.Types["one"], "pt-BR") },
	} {
		all := sample()
		change(&all)
		v := version(t, all)
		if same, ok := seen[v]; ok {
			t.Errorf("the version for %s is that for %s", name, same)
		}
		seen[v] = name
	}
}

func TestLanguages(t *testing.T) {
	if got, want := sample().Languages(), []string{"en", "mi", "pt-BR"}; !slices.Equal(got, want) {
		t.Errorf("the languages are %q, not %q", got, want)
	}
}
