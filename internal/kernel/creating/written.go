package creating

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/jmail-core/contract"
)

// What can be wrong with a field, in Mistake.Why.
const (
	Missing   = "missing"   // the form needs it
	NotInForm = "notInForm" // the form hasn't this field, or not in this format
	TooLong   = "tooLong"
	Malformed = "malformed" // a line with more than one line in it
)

// Mistake says where what a person wrote is wrong, such as /fields/text, and why.
type Mistake struct{ At, Why string }

// Written is what a person wrote in the form of a type that only saves. A field that is nil wasn't given.
type Written struct {
	Subject *string
	Text    *Text
}

// Text is one in a format.
type Text struct {
	Format contract.Format
	Value  string
}

// Check gives all that is wrong with what a person wrote, going by the form. Spaces alone don't fill in a field that the form
// needs.
func (w Written) Check(form *contract.Compose) (wrong []Mistake) {
	check := func(name contract.FieldName, given bool, value string, format contract.Format) {
		at := "/fields/" + string(name)
		i := slices.IndexFunc(form.Fields, func(f contract.Field) bool { return f.Field == name })
		if i < 0 {
			if given {
				wrong = append(wrong, Mistake{at, NotInForm})
			}
			return
		}
		field := form.Fields[i]
		most, _ := field.Limits()
		switch {
		case given && format != "" && !slices.Contains(field.Formats, format):
			wrong = append(wrong, Mistake{at + "/format", NotInForm})
		case field.Required && strings.TrimSpace(value) == "":
			wrong = append(wrong, Mistake{at, Missing})
		case utf8.RuneCountInString(value) > most:
			wrong = append(wrong, Mistake{at, TooLong})
		case field.Kind == contract.KindOfLine && strings.ContainsAny(value, "\r\n"):
			wrong = append(wrong, Mistake{at, Malformed})
		}
	}
	check(contract.FieldSubject, w.Subject != nil, w.SubjectText(), "")
	text := Text{}
	if w.Text != nil {
		text = *w.Text
	}
	check(contract.FieldText, w.Text != nil, text.Value, text.Format)
	return wrong
}

// SubjectText is the subject, or nothing.
func (w Written) SubjectText() string {
	if w.Subject == nil {
		return ""
	}
	return *w.Subject
}
