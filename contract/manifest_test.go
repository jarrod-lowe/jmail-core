package contract

import (
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func goodManifest() Manifest {
	return Manifest{
		Type: "sample", ContractVersion: Version, Icon: IconEnvelope, Tone: TonePlain, Audience: AudienceParticipants,
		Words: map[string]map[string]string{"en": {
			PhraseName: "Sample", PhraseCount: "{count, plural, one {# sample} other {# samples}}",
		}},
	}
}

func TestFullManifestFillsTheType(t *testing.T) {
	m, err := ParseManifest(samples(t, "manifest/good")["full"])
	if err != nil {
		t.Fatal(err)
	}
	if m.Type != "sampleNote" || m.Icon != IconMessage || m.Tone != TonePrivate || m.Audience != AudienceAccount || !m.Summarise ||
		!slices.Equal(m.AddressKinds, []string{"sample", "otherSample"}) || m.DetailSchema != "sample-note/12" ||
		m.Words["mi"][PhraseName] != "Tuhipoka" || len(m.Variables) != 4 || m.Variables[0].Kind != KindChoice || m.Variables[0].Values[1] != "inAHurry" ||
		m.Words["en"][PhraseValue("mood", "inAHurry")] != "in a hurry" || m.Words["en"][PhraseAboutVariable("mood")] != "How you felt." || len(m.Words) != 5 {
		t.Errorf("the manifest was not read as it is written: %+v", m)
	}
}

func TestManifestTakesEachIcon(t *testing.T) {
	for _, icon := range []Icon{IconEnvelope, IconMessage, IconPen} {
		m := goodManifest()
		m.Icon = icon
		if err := m.Validate(); err != nil {
			t.Errorf("%s: %v", icon, err)
		}
	}
}

// withText gives a manifest another variable, with its phrases.
func withText(m *Manifest, key string) {
	m.Variables = append(m.Variables, Variable{Key: key, Kind: KindText})
	m.Words["en"][PhraseAbout], m.Words["en"][PhraseVariable(key)], m.Words["en"][PhraseAboutVariable(key)] = "a", "a", "a"
}

// withForm gives a manifest the form of the sample that has every field.
func withForm(m *Manifest) *Compose {
	data, err := os.ReadFile("testdata/manifest/good/form-that-sends.json")
	if err != nil {
		panic(err)
	}
	if *m, err = ParseManifest(data); err != nil {
		panic(err)
	}
	return m.Compose
}

func TestWhatFitsAVariable(t *testing.T) {
	values := []any{"a", "b", true, false, 0.0, 1.5}
	for kind, want := range map[VariableKind][]any{
		KindText: {"a", "b"}, KindChoice: {"a"}, KindYesNo: {true, false}, KindNumber: {0.0, 1.5}, "later": nil,
	} {
		v := Variable{Key: "v", Kind: kind}
		if kind == KindChoice {
			v.Values = []string{"a"}
		}
		for _, value := range append(values, nil, []any{"a"}) {
			if fits := v.Fits(value); fits != slices.ContainsFunc(want, func(w any) bool { return reflect.DeepEqual(w, value) }) {
				t.Errorf("that %v fits a %s is %t", value, kind, fits)
			}
		}
	}
}

func TestManifestLimits(t *testing.T) {
	for _, limit := range []struct {
		path, rule string
		most       int
		set        func(m *Manifest, n int)
	}{
		{"/type", "pattern ^[a-z][a-zA-Z0-9]{0,31}$", 32, func(m *Manifest, n int) { m.Type = strings.Repeat("t", n) }},
		{"/addressKinds", "maxItems 20", 20, func(m *Manifest, n int) {
			for i := range n {
				m.AddressKinds = append(m.AddressKinds, "kind"+strconv.Itoa(i))
			}
		}},
		{"/addressKinds/0", "pattern ^[a-z][a-zA-Z0-9]{0,31}$", 32, func(m *Manifest, n int) { m.AddressKinds = []string{strings.Repeat("k", n)} }},
		{"/detailSchema", "maxLength 64", 64, func(m *Manifest, n int) { m.DetailSchema = strings.Repeat("s", n-2) + "/1" }},
		{"/variables", "maxItems 20", 20, func(m *Manifest, n int) {
			for i := range n {
				withText(m, "v"+strconv.Itoa(i))
			}
		}},
		{"/variables/0/key", "pattern ^[a-z][a-zA-Z0-9]{0,39}$", 40, func(m *Manifest, n int) { withText(m, strings.Repeat("v", n)) }},
		{"/variables/0/values", "maxItems 50", 50, func(m *Manifest, n int) {
			withText(m, "v")
			m.Variables[0].Kind = KindChoice
			for i := range n {
				value := "c" + strconv.Itoa(i)
				m.Variables[0].Values = append(m.Variables[0].Values, value)
				m.Words["en"][PhraseValue("v", value)] = "a"
			}
		}},
		{"/compose/fields/3/maxLength", "at most 1000 for a line", MaxLine, func(m *Manifest, n int) { withForm(m).Fields[3].MaxLength = n }},
		{"/compose/fields/4/maxLength", "maximum 50000", MaxText, func(m *Manifest, n int) { withForm(m).Fields[4].MaxLength = n }},
		{"/compose/fields/0/maxItems", "maximum 1000", MaxAddresses, func(m *Manifest, n int) { withForm(m).Fields[0].MaxItems = n }},
		{"/words/en/name", "maxLength 1000", 1000, func(m *Manifest, n int) { m.Words["en"][PhraseName] = strings.Repeat("ā", n) }},
	} {
		t.Run(limit.path+" "+limit.rule, func(t *testing.T) {
			m := goodManifest()
			limit.set(&m, limit.most)
			if err := m.Validate(); err != nil {
				t.Errorf("at the limit: %v", err)
			}
			m = goodManifest()
			limit.set(&m, limit.most+1)
			wantError(t, m.Validate(), limit.path, limit.rule)
		})
	}
	wantError(t, Manifest{}.Validate(), "/contractVersion", "const 1")
	m := goodManifest()
	m.Words = nil
	wantError(t, m.Validate(), "/words", "required en")
}

func TestTheFormFillsTheType(t *testing.T) {
	good := samples(t, "manifest/good")
	m, err := ParseManifest(good["form-that-sends"])
	if err != nil {
		t.Fatal(err)
	}
	want := &Compose{
		Finish: FinishSend, Attachments: true, AddressFormats: map[string]string{"sample": "email", "otherSample": "uri"},
		Fields: []Field{
			{Field: FieldTo, Kind: KindOfAddresses, Required: true, MaxItems: 50, AddressKinds: []string{"sample", "otherSample"}},
			{Field: FieldCc, Kind: KindOfAddresses, AddressKinds: []string{"sample"}},
			{Field: FieldBcc, Kind: KindOfAddresses, AddressKinds: []string{"sample"}},
			{Field: FieldSubject, Kind: KindOfLine, MaxLength: 200},
			{Field: FieldText, Kind: KindOfText, MaxLength: 20_000, Formats: []Format{FormatHTML, FormatPlain}},
		},
	}
	if !reflect.DeepEqual(m.Compose, want) {
		t.Errorf("the form was not read as it is written: %+v", m.Compose)
	}
	if m, err = ParseManifest(good["form-that-saves"]); err != nil || m.Compose.Finish != FinishSave || m.Compose.Attachments {
		t.Errorf("the other form was not read as it is written: %+v, %v", m.Compose, err)
	}
	if m, err = ParseManifest(good["minimal"]); err != nil || m.Compose != nil {
		t.Errorf("a type without a form has %+v, %v", m.Compose, err)
	}
}

func TestLimitsOfAField(t *testing.T) {
	for _, c := range []struct {
		field         Field
		length, items int
	}{
		{Field{Kind: KindOfLine}, MaxLine, 0},
		{Field{Kind: KindOfLine, MaxLength: 5}, 5, 0},
		{Field{Kind: KindOfText}, MaxText, 0},
		{Field{Kind: KindOfText, MaxLength: 5}, 5, 0},
		{Field{Kind: KindOfAddresses}, 0, MaxAddresses},
		{Field{Kind: KindOfAddresses, MaxItems: 5}, 0, 5},
	} {
		if length, items := c.field.Limits(); length != c.length || items != c.items {
			t.Errorf("the limits of %+v are %d and %d", c.field, length, items)
		}
	}
}

// The longest text, in the characters that take the most bytes, fits in content.json as often as it is there.
func TestTheLongestTextFits(t *testing.T) {
	text := strings.Repeat("\x01", MaxText)
	c := Content{ContractVersion: Version, Display: Display{Text: text}, Text: Text{Subject: strings.Repeat("\x01", MaxLine), Body: text, Full: text}}
	if err := c.Validate(); err != nil {
		t.Error(err)
	}
}

// A manifest with a field that nobody knows is refused, so each object of the schema must say so.
func TestManifestIsClosed(t *testing.T) {
	var closed func(path string, s *schema)
	closed = func(path string, s *schema) {
		if slices.Contains(s.Type, "object") && s.AdditionalProperties == nil {
			t.Errorf("%s: the schema lets an unknown field pass", path)
		}
		for name, one := range s.Properties {
			closed(path+"/"+name, one)
		}
		for name, one := range s.Defs {
			closed(path+"/$defs/"+name, one)
		}
		if s.Items != nil {
			closed(path+"/items", s.Items)
		}
		if s.AdditionalProperties != nil && s.AdditionalProperties.schema != nil {
			closed(path+"/*", s.AdditionalProperties.schema)
		}
	}
	closed("", manifestSchema)
}

// The schema has the names of the phrases, and Phrases has their placeholders.
func TestPhrasesMatchTheSchema(t *testing.T) {
	inSchema := slices.Sorted(maps.Keys(manifestSchema.Defs["phrases"].Properties))
	if inGo := slices.Sorted(maps.Keys(Phrases())); !slices.Equal(inGo, inSchema) {
		t.Errorf("the schema has the phrases %q, and Phrases has %q", inSchema, inGo)
	}
	Phrases()[PhraseCount][0].Name = "changed"
	if Phrases()[PhraseCount][0].Name != "count" {
		t.Error("a caller can change the placeholders")
	}
}

// Core has phrases of its own, with other placeholders than a type's.
func TestCheckPhrase(t *testing.T) {
	name, count := Placeholder{Name: "name"}, Placeholder{Name: "count", Plural: true}
	const wrongPlural = "plural options %s, or a number such as =1"
	for _, c := range []struct {
		language, text string
		placeholders   []Placeholder
		rule           string // none if it is good
	}{
		{"en", "It's read", nil, ""},
		{"en", "A literal '{'", nil, ""},
		{"en", "Reply to {name}", []Placeholder{name}, ""},
		{"en", "Reply to { name }, {name}", []Placeholder{name}, ""},
		{"en", "{count, plural, one {{name} and # other} other {{name} and # others}}", []Placeholder{name, count}, ""},
		{"en", "{count, plural, one {{name} and # other} other {{name} and # others}}", []Placeholder{count, name}, ""},
		{"ar", "{count, plural, zero {a} one {b} two {c} few {d} many {e} other {f}}", []Placeholder{count}, ""},
		{"ja", "{count, plural, other {#件}}", []Placeholder{count}, ""},
		{"en", "Reply", []Placeholder{name}, "placeholders {name}"},
		{"en", "{count, plural, other {#}}", []Placeholder{name, count}, "placeholders {name}, {count, plural}"},
		{"en", "{name, plural, other {#}}", []Placeholder{name}, "placeholders {name}"},
		{"en", "{name}", nil, "placeholders none"},
		{"ja", "{count, plural, one {#} other {#}}", []Placeholder{count}, strings.Replace(wrongPlural, "%s", "other", 1)},
		{"fr", "{count, plural, two {#} other {#}}", []Placeholder{count}, strings.Replace(wrongPlural, "%s", "one, many, other", 1)},
		{"en", "{name, date, short}", []Placeholder{name}, "only {name} and {name, plural, …}, no other ICU arguments"},
		{"en", "", nil, "minLength 1"},
		{"en", strings.Repeat("a", 1001), nil, "maxLength 1000"},
		{"en", "\u00a0", nil, "text that is not blank, also in each option of a plural"},
		{"en", "bad UTF-8 \xff", nil, "not in UTF-8"},
		{"en-us", "Reply", nil, "a known language, in the canonical form of its tag (BCP 47)"},
		{"", "Reply", nil, "a known language, in the canonical form of its tag (BCP 47)"},
	} {
		err := CheckPhrase(c.language, c.text, c.placeholders)
		if c.rule != "" {
			wantError(t, err, "", c.rule)
		} else if err != nil {
			t.Errorf("%s %q: %v", c.language, c.text, err)
		}
	}
}

func TestManifestErrorsNeverSayTheValue(t *testing.T) {
	good := string(samples(t, "manifest/good")["minimal"])
	for _, change := range []struct{ old, new string }{
		{`"tone"`, `"SECRET": 1, "tone"`},
		{`"name"`, `"SECRET": "x", "name"`},
		{`"en"`, `"SECRET": {}, "en"`},
		{`"Sample"`, `"{SECRET}"`},
		{`"Sample"`, `"{SECRET, plural, other {SECRET}}"`},
		{`"Sample"`, `"{SECRET, select, other {SECRET}}"`},
		{`"Sample"`, `"{x, SECRET}"`},
		{`"Sample"`, `"{x, plural, SECRET {x} other {x}}"`},
		{`"Sample"`, `"SECRET } SECRET"`},
	} {
		data := strings.Replace(good, change.old, change.new, 1)
		if data == good {
			t.Fatalf("the sample has no %s", change.old)
		}
		_, err := ParseManifest([]byte(data))
		var broken *Error
		if !errors.As(err, &broken) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s gave %v", change.new, err)
		}
	}
}

// FuzzCheckPhrase finds what makes the library panic, which FuzzParse reaches only in a whole manifest.
func FuzzCheckPhrase(f *testing.F) {
	for _, language := range []string{"en", "mi", "ar", "pt-BR", "zh-Hant-TW"} {
		f.Add(language, "It's {name}: {count, plural, =1 {one} one {# '{x}'} other {{count, plural, other {#}}}}")
	}
	f.Fuzz(func(t *testing.T, language, text string) {
		err := CheckPhrase(language, text, []Placeholder{{Name: "count", Plural: true}})
		var broken *Error
		if err != nil && !errors.As(err, &broken) {
			t.Errorf("not an *Error: %v", err)
		}
	})
}
