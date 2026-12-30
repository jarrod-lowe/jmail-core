package schematest

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/jarrod-lowe/jmail-core/contract"
)

type kind struct {
	name   string
	schema []byte
	parse  func([]byte) error
}

var kinds = []kind{
	{"envelope", contract.EnvelopeSchema(), func(data []byte) error { _, err := contract.ParseEnvelope(data); return err }},
	{"content", contract.ContentSchema(), func(data []byte) error { _, err := contract.ParseContent(data); return err }},
	{"manifest", contract.ManifestSchema(), func(data []byte) error { _, err := contract.ParseManifest(data); return err }},
}

// validator is the full one. It also checks that the schema itself is a correct one.
func (k kind) validator(t *testing.T) *jsonschema.Schema {
	t.Helper()
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	if err := compiler.AddResource("schema.json", tree(t, k.schema)); err != nil {
		t.Fatal(err)
	}
	validator, err := compiler.Compile("schema.json")
	if err != nil {
		t.Fatal(err)
	}
	return validator
}

func tree(t *testing.T, data []byte) any {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func samples(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("../testdata", dir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no samples in %s: %v", dir, err)
	}
	found := map[string][]byte{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		found[strings.TrimSuffix(filepath.Base(file), ".json")] = data
	}
	return found
}

type expectation struct {
	Rule         string `json:"rule"`
	BeyondSchema bool   `json:"beyondSchema"` // the schema can't say this rule, so only Go checks it
}

func expectations(t *testing.T, k kind) map[string]expectation {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("../testdata", k.name, "bad.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string]expectation
	if err := json.Unmarshal(data, &expected); err != nil {
		t.Fatal(err)
	}
	return expected
}

func TestSamples(t *testing.T) {
	for _, k := range kinds {
		validator := k.validator(t)
		for name, data := range samples(t, k.name+"/good") {
			if err := validator.Validate(tree(t, data)); err != nil {
				t.Errorf("%s/good/%s: %v", k.name, name, err)
			}
		}
		expected := expectations(t, k)
		for name, data := range samples(t, k.name+"/bad") {
			refused := validator.Validate(tree(t, data)) != nil
			if beyond := expected[name].BeyondSchema; refused == beyond {
				t.Errorf("%s/bad/%s: the schema refuses it: %t, and bad.json says beyondSchema: %t", k.name, name, refused, beyond)
			}
		}
	}
}

// TestChangedSamples puts every one of a list of values in every place of every good sample, takes each
// place away, and makes each list longer. For each, contract and the full validator must agree.
func TestChangedSamples(t *testing.T) {
	for _, k := range kinds {
		validator := k.validator(t)
		beyond := []string{"at most 20 besides suspect and automatic"} // no sample file for this one
		for _, e := range expectations(t, k) {
			if e.BeyondSchema {
				beyond = append(beyond, e.Rule)
			}
		}
		accepted, refused := 0, 0
		for name, data := range samples(t, k.name+"/good") {
			var root any
			if err := json.Unmarshal(data, &root); err != nil {
				t.Fatal(err)
			}
			vary(root, "", func(v any) { root = v }, func(change string) {
				changed, err := json.Marshal(root)
				if err != nil {
					t.Fatal(err)
				}
				theirs := validator.Validate(tree(t, changed))
				ours := k.parse(changed)
				if ours == nil {
					accepted++
				} else {
					refused++
				}
				var broken *contract.Error
				if errors.As(ours, &broken) && slices.Contains(beyond, broken.Rule) {
					ours = nil
				}
				if (ours == nil) != (theirs == nil) {
					t.Errorf("%s/%s, %s:\ncontract: %v\nvalidator: %v", k.name, name, change, ours, theirs)
				}
			})
		}
		t.Logf("%s: %d changed samples were accepted and %d refused", k.name, accepted, refused)
		if accepted < 100 || refused < 100 {
			t.Errorf("%s: too few to mean anything", k.name)
		}
	}
}

// values has what is put in each place: each JSON type, text at and just past every limit, and text that
// comes near to matching a pattern.
var values = func() []any {
	v := []any{
		nil, true, false, 0, 1, 1.5, -1, 2, 365, 366, 1e300, "", "x", "X", "a b", "in", "yes", "bcc", "body", "sample/0", "sample/12",
		"https://a.example", "https://", "https://a b", "https://a\n", "in\n", strings.Repeat("0a", 32), strings.Repeat("0a", 32) + "\n",
		"2026-12-26T08:20:00Z", "2026-12-26T08:20:60Z", "2026-12-26T24:00:00Z", "2027-02-29T08:20:00Z", "2028-02-29T08:20:00.1Z",
		"2026-12-26T08:20:00+00:00", "2026-12-26t08:20:00z", "0000-01-01T00:00:00Z", "2026-13-01T00:00:00Z", "2026-12-26T08:20:00,5Z",
		[]any{}, map[string]any{}, []any{nil}, []any{"x"}, map[string]any{"x": nil}, map[string]any{"X": "x"},
		"envelope", "private", "account", "{count, plural, other {#}}", map[string]any{"name": "x"},
	}
	for _, most := range []int{32, 64, 200, 253, 256, 500, 512, 1000, 2048} {
		for _, n := range []int{most, most + 1} {
			v = append(v, strings.Repeat("a", n), strings.Repeat("ā", n), strings.Repeat("👋", n))
		}
	}
	return v
}()

// vary changes v, and everything in it, in one way at a time. It calls try after each, and then undoes it.
func vary(v any, path string, set func(any), try func(change string)) {
	for i, value := range values {
		set(value)
		try(path + ": value " + strconv.Itoa(i))
	}
	set(v)
	switch v := v.(type) {
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(v)) {
			vary(v[name], path+"/"+name, func(value any) { v[name] = value }, try)
			value := v[name]
			delete(v, name)
			try(path + "/" + name + ": taken away")
			v[strings.ToUpper(name)] = value
			try(path + "/" + name + ": in capitals")
			delete(v, strings.ToUpper(name))
			v[name] = value
		}
		for _, name := range []string{"unknown", "mi", "pt-br", "xx", ""} {
			if _, ok := v[name]; !ok {
				v[name] = map[string]any{}
				try(path + ": with the name " + strconv.Quote(name))
				delete(v, name)
			}
		}
		for _, n := range []int{20, 21, 22, 23} {
			larger := maps.Clone(v)
			for i := 0; len(larger) < n; i++ {
				larger["n"+strconv.Itoa(i)] = i
			}
			set(larger)
			try(path + ": with " + strconv.Itoa(n) + " names")
		}
	case []any:
		for i := range v {
			vary(v[i], path+"/"+strconv.Itoa(i), func(value any) { v[i] = value }, try)
		}
		for _, most := range []int{10, 100, 127, 1000} {
			for _, n := range []int{most, most + 1} {
				if len(v) > 0 {
					set(slices.Repeat(v, n)[:n])
					try(path + ": with " + strconv.Itoa(n) + " items")
				}
			}
		}
	}
	set(v)
}
