package rules

import (
	"encoding/json/v2"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
)

// ran runs rules that are the steps in each text. The module "m" gives these values, and "none" gives none. It gives the
// actions that were asked for, each as its rule, its name and its argument.
func ran(t *testing.T, values Values, steps ...string) (did []string, err error) {
	t.Helper()
	rules := make([]Rule, len(steps))
	for i, s := range steps {
		rules[i].ID = "r" + strconv.Itoa(i)
		if err := json.Unmarshal([]byte("["+s+"]"), &rules[i].Steps); err != nil {
			t.Fatal(err)
		}
	}
	run := func(_, name string, _ Values) (Values, error) {
		switch name {
		case "m":
			return values, nil
		case "none":
			return nil, nil
		case "fails":
			return nil, errFails
		}
		return nil, ErrUnknown
	}
	do := func(rule, name string, args Values) (Values, error) {
		if name == "unknown" {
			return nil, ErrUnknown
		}
		one := rule + " " + name
		switch v := args["x"].(type) {
		case string:
			one += " " + v
		case ID:
			one += " #" + string(v)
		}
		did = append(did, one)
		return Values{"gave": ID("given")}, nil
	}
	err = Run(t.Context(), rules, Values{"now": "noon"}, run, do)
	return did, err
}

var errFails = errors.New("made up")

func TestConditions(t *testing.T) {
	values := Values{"text": "Some Text", "empty": "", "yes": true, "no": false, "n": 3.0, "id": ID("a"), "nil": nil,
		"spaced": " Re: you ", "none": []any{}, "ids": []any{ID("a")}, "texts": []any{"One", "Two"}, "mixed": []any{"One", 3.0, ID("a")}}
	for condition, want := range map[string]bool{
		`["m.text", "is", ["some text"]]`:             true,
		`["m.text", "is", ["other", "SOME TEXT"]]`:    true,
		`["m.text", "is", ["some"]]`:                  false,
		`["m.text", "isNot", ["some text", "other"]]`: false,
		`["m.text", "isNot", ["other"]]`:              true,
		`["m.yes", "is", [true]]`:                     true,
		`["m.no", "is", [true]]`:                      false,
		`["m.no", "is", [false]]`:                     true,
		`["m.yes", "is", ["true"]]`:                   false,
		`["m.n", "is", [3]]`:                          true,
		`["m.id", "is", [{"id": "b"}, {"id": "a"}]]`:  true,
		`["m.id", "is", [{"id": "A"}]]`:               false,
		`["m.id", "is", ["a"]]`:                       false, // text is never an ID
		`["m.id", "is", [{"ref": "m.id"}]]`:           true,
		`["m.id", "is", [{"ref": "m.gone"}]]`:         false,
		`["trigger.now", "is", ["noon"]]`:             true,
		`["m.gone", "is", [true]]`:                    false,
		`["m.gone", "is", [{"ref": "m.gone"}]]`:       false,
		`["m.gone", "isNot", [true]]`:                 true,
		`["none.x", "isNot", [true]]`:                 true,
		`["m.no", "exists"]`:                          true,
		`["m.empty", "exists"]`:                       true,
		`["m.gone", "exists"]`:                        false,
		`["m.nil", "exists"]`:                         false,
		`["m.gone", "missing"]`:                       true,
		`["neverRun.x", "missing"]`:                   true,
		`["m.yes", "missing"]`:                        false,
		// A list is never one of these, and comparing two mustn't crash.
		`["m.ids", "is", [{"ref": "m.ids"}]]`:    false,
		`["m.ids", "is", [{"id": "a"}]]`:         false,
		`["m.ids", "isNot", [{"ref": "m.ids"}]]`: true,
		`["m.none", "exists"]`:                   true,

		`["m.text", "contains", ["z", "ME TE"]]`:               true,
		`["m.text", "contains", ["z"]]`:                        false,
		`["m.text", "contains", [""]]`:                         false,
		`["m.n", "contains", ["3"]]`:                           false,
		`["m.text", "contains", [3]]`:                          false,
		`["m.id", "contains", ["a"]]`:                          false,
		`["m.gone", "contains", ["z"]]`:                        false,
		`["m.ids", "contains", [{"id": "a"}]]`:                 true,
		`["m.ids", "contains", [{"id": "b"}]]`:                 false,
		`["m.ids", "contains", ["a"]]`:                         false,
		`["m.texts", "contains", ["z", "TWO"]]`:                true, // one of them, whole
		`["m.texts", "contains", ["tw"]]`:                      false,
		`["m.none", "contains", ["z"]]`:                        false,
		`["m.text", "containsNot", ["z", "y"]]`:                true,
		`["m.text", "containsNot", ["z", "SOME"]]`:             false,
		`["m.empty", "containsNot", ["z"]]`:                    true,
		`["m.ids", "containsNot", [{"id": "b"}]]`:              true,
		`["m.ids", "containsNot", [{"id": "a"}]]`:              false,
		`["m.texts", "containsNot", ["two"]]`:                  false,
		`["m.none", "containsNot", [{"id": "a"}]]`:             true,
		`["m.gone", "containsNot", ["z"]]`:                     false,
		`["neverRun.x", "containsNot", ["z"]]`:                 false,
		`["m.n", "containsNot", ["z"]]`:                        false,
		`["m.id", "containsNot", ["z"]]`:                       false,
		`["m.text", "containsNot", ["z", {"ref": "m.gone"}]]`:  false, // one of the exceptions isn't known
		`["m.text", "containsNot", ["z", {"ref": "m.empty"}]]`: false,

		`["m.text", "startsWith", ["z", "SOME t"]]`:     true,
		`["m.text", "startsWith", ["text"]]`:            false,
		`["m.text", "startsWith", ["some text more"]]`:  false,
		`["m.text", "endsWith", ["z", "TEXT"]]`:         true,
		`["m.text", "endsWith", ["some"]]`:              false,
		`["m.spaced", "startsWith", ["re:"]]`:           true,
		`["m.spaced", "endsWith", ["  you "]]`:          true,
		`["m.texts", "startsWith", ["z", "tw"]]`:        true,
		`["m.texts", "endsWith", ["NE"]]`:               true,
		`["m.texts", "endsWith", ["on"]]`:               false,
		`["m.mixed", "endsWith", ["ne"]]`:               true,
		`["m.ids", "startsWith", ["a"]]`:                false,
		`["m.none", "startsWith", ["z"]]`:               false,
		`["m.gone", "startsWith", ["z"]]`:               false,
		`["m.n", "startsWith", [3]]`:                    false,
		`["m.text", "endsWith", [3]]`:                   false,
		`["m.text", "startsWith", [""]]`:                false,
		`["m.text", "endsWith", [" "]]`:                 false,
		`["m.text", "startsWith", [{"ref": "m.gone"}]]`: false,

		`["m.n", "atLeast", [3]]`:    true,
		`["m.n", "atLeast", [9, 2]]`: true,
		`["m.n", "atLeast", [3.5]]`:  false,
		`["m.text", "atLeast", [1]]`: false,
		`["m.gone", "atLeast", [0]]`: false,
	} {
		did, err := ran(t, values, `{"run": "m"}, {"run": "none"}, {"if": `+condition+`}, {"do": "it"}`)
		if err != nil || (len(did) == 1) != want {
			t.Errorf("%s: it did %q, with the error %v", condition, did, err)
		}
	}
}

// Other code goes by strings.EqualFold for what a rule sees as the same.
func TestCapitals(t *testing.T) {
	for r := rune(1); r < unicode.MaxRune; r++ {
		text, other := string(r), string(unicode.SimpleFold(r))
		if !contains(other, text) || !contains(text, other) || fold(text) != fold(other) || !strings.EqualFold(text, fold(text)) {
			t.Fatalf("%q and %q aren't the same", text, other)
		}
	}
	if contains("straße", "SS") {
		t.Error("other characters are the same")
	}
}

func TestTheOrderOfSteps(t *testing.T) {
	no := `{"if": ["m.gone", "exists"]}`
	for name, c := range map[string]struct {
		rules []string
		want  []string
	}{
		"every rule runs":               {[]string{`{"do": "a"}`, `{"do": "b"}`}, []string{"r0 a", "r1 b"}},
		"what is above an if counts":    {[]string{`{"do": "a"}, ` + no + `, {"do": "b"}`, `{"do": "c"}`}, []string{"r0 a", "r1 c"}},
		"a stop ends the list":          {[]string{`{"do": "a"}, {"stop": true}`, `{"do": "b"}`}, []string{"r0 a"}},
		"a stop below an if that fails": {[]string{no + `, {"stop": true}`, `{"do": "b"}`}, []string{"r1 b"}},
		"an argument":                   {[]string{`{"do": "a", "args": {"x": "text"}}, {"do": "a", "args": {"x": {"id": "text"}}}`}, []string{"r0 a text", "r0 a #text"}},
		"what an action gives":          {[]string{`{"do": "a"}, {"do": "b", "args": {"x": {"ref": "a.gave"}}}`}, []string{"r0 a", "r0 b #given"}},
		"names belong to a rule":        {[]string{`{"do": "a"}`, `{"do": "b", "args": {"x": {"ref": "a.gave"}}}`}, []string{"r0 a"}},
		"a missing argument":            {[]string{`{"do": "a", "args": {"x": {"ref": "m.gone"}}}, {"do": "b"}`}, []string{"r0 b"}},
	} {
		did, err := ran(t, Values{}, c.rules...)
		if err != nil || !slices.Equal(did, c.want) {
			t.Errorf("%s: it did %q, with the error %v", name, did, err)
		}
	}
}

// Anything unknown ends its rule, and no other. What the rule had asked for counts.
func TestSomethingUnknown(t *testing.T) {
	for _, step := range []string{
		`{}`, `{"run": "other"}`, `{"do": "unknown"}`, `{"if": []}`, `{"if": ["m.yes"]}`, `{"if": ["m.yes", "sounds", [true]]}`,
		`{"if": ["m.yes", "contains", [null]]}`,
		`{"if": ["m.yes", "is", [{"other": "a"}]]}`, `{"if": ["m.yes", "is", [null]]}`, `{"do": "a", "args": {"x": []}}`,
	} {
		did, err := ran(t, Values{"yes": true}, `{"do": "a"}, `+step+`, {"do": "b"}, {"stop": true}`, `{"do": "c"}`)
		if want := []string{"r0 a", "r1 c"}; err != nil || !slices.Equal(did, want) {
			t.Errorf("%s: it did %q, with the error %v", step, did, err)
		}
	}
}

// Any other error is for the caller, who can't carry on.
func TestAnErrorEndsTheList(t *testing.T) {
	did, err := ran(t, nil, `{"do": "a"}, {"run": "fails"}, {"do": "b"}`, `{"do": "c"}`)
	if !errors.Is(err, errFails) || !slices.Equal(did, []string{"r0 a"}) {
		t.Errorf("it did %q, with the error %v", did, err)
	}
}

func TestTheRulesOfCore(t *testing.T) {
	ids, all := map[string]bool{}, slices.Clone(After)
	for _, r := range Starting {
		all = append(all, r.Rule)
		if r.Rev < 1 {
			t.Errorf("the starting rule %s has no rev", r.ID)
		}
	}
	for _, r := range all {
		if ids[r.ID] || r.ID == "" || r.ID == "you" || r.ID == "core" || r.Name == "" || r.Description == "" || len(r.Steps) == 0 {
			t.Errorf("the rule %q lacks something, or its ID is taken", r.ID)
		}
		ids[r.ID] = true
		if !slices.Contains([]string{"message.arrives", "message.saved", "time.comes", "thread.moved"}, r.When) {
			t.Errorf("the rule %s is for %s, which nothing runs", r.ID, r.When)
		}
	}
	if len(Starting) != 12 || len(After) != 4 {
		t.Errorf("there are %d and %d rules", len(Starting), len(After))
	}
}

// The engine must stay very simple, and know nothing of what rules are about.
func TestTheEngineKnowsNothingOfMail(t *testing.T) {
	parsed, err := parser.ParseFile(token.NewFileSet(), "rules.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(parsed, func(node ast.Node) bool {
		var name string
		switch n := node.(type) {
		case *ast.Ident:
			name = n.Name
		case *ast.BasicLit:
			name, _ = strconv.Unquote(n.Value)
			if labels.IsPlace(name) {
				t.Errorf("the engine names the place %s", name)
			}
		}
		for _, word := range []string{"message", "thread", "mail", "place", "label", "suspect"} {
			if strings.Contains(strings.ToLower(name), word) {
				t.Errorf("the engine knows of %q", name)
			}
		}
		return true
	})
}
