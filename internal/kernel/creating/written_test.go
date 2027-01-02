package creating

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
)

func TestWhatIsWrittenHasToFitTheForm(t *testing.T) {
	note := madeuptype.Manifest(madeuptype.Note).Compose // only a text, which it needs, of up to 10,000 characters
	both := &contract.Compose{Finish: contract.FinishSave, Fields: []contract.Field{
		{Field: contract.FieldSubject, Kind: contract.KindOfLine, MaxLength: 5},
		{Field: contract.FieldText, Kind: contract.KindOfText, Formats: []contract.Format{contract.FormatPlain}},
	}}
	plain := func(value string) *Text { return &Text{contract.FormatPlain, value} }
	for name, one := range map[string]struct {
		form    *contract.Compose
		written Written
		want    []Mistake
	}{
		"a note":               {note, Written{Text: plain("Ring the plumber\nand ask")}, nil},
		"as long as it can be": {note, Written{Text: plain(strings.Repeat("é", 10_000))}, nil},
		"too long":             {note, Written{Text: plain(strings.Repeat("é", 10_001))}, []Mistake{{"/fields/text", TooLong}}},
		"core's own limit":     {both, Written{Text: plain(strings.Repeat("é", contract.MaxText+1))}, []Mistake{{"/fields/text", TooLong}}},
		"nothing":              {note, Written{}, []Mistake{{"/fields/text", Missing}}},
		"only spaces":          {note, Written{Text: plain(" \n")}, []Mistake{{"/fields/text", Missing}}},
		"HTML":                 {note, Written{Text: &Text{contract.FormatHTML, "<p>"}}, []Mistake{{"/fields/text/format", NotInForm}}},
		"a subject":            {both, Written{Subject: new("Héllo"), Text: plain("")}, nil},
		"neither is needed":    {both, Written{}, nil},
		"two lines":            {both, Written{Subject: new("a\nb")}, []Mistake{{"/fields/subject", Malformed}}},
		"two mistakes": {note, Written{Subject: new("a")},
			[]Mistake{{"/fields/subject", NotInForm}, {"/fields/text", Missing}}},
	} {
		if got := one.written.Check(one.form); !slices.Equal(got, one.want) {
			t.Errorf("%s: %v is wrong, and not %v", name, got, one.want)
		}
	}
}
