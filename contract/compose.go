package contract

import (
	"fmt"
	"slices"
)

// The most that core takes in a message that a person writes. A longer limit in a manifest is refused.
const (
	// MaxLine is a title's limit in an envelope too.
	MaxLine = 1000
	// MaxText is in characters. content.json has the text up to three times, and JSON takes at most 6 bytes for a character,
	// so this much always fits in MaxContentBytes.
	MaxText = 50_000
	// MaxAddresses is for each field. A whole message can have no more than this either.
	MaxAddresses = 1000
)

// Compose says that a person can create a message of the type, and what the form for it has. It has codes and no words.
type Compose struct {
	Finish         Finish            `json:"finish"`
	Attachments    bool              `json:"attachments,omitzero"`
	Fields         []Field           `json:"fields"`                   // in order
	AddressFormats map[string]string `json:"addressFormats,omitempty"` // a format of JSON Schema for each kind of address in the fields
}

// Finish is what finishing a message does.
type Finish string

// The ways to finish.
const (
	FinishSave Finish = "save" // core saves it, and nobody outside the account gets it
	FinishSend Finish = "send" // the type sends it
)

// Field is one thing that a person fills in. Limits that are left out are core's: see Limits.
type Field struct {
	Field        FieldName `json:"field"`
	Kind         FieldKind `json:"kind"`
	Required     bool      `json:"required,omitzero"`
	MaxLength    int       `json:"maxLength,omitzero"`     // in characters, of a line or a text
	Formats      []Format  `json:"formats,omitempty"`      // of a text, the one that the type likes best first
	AddressKinds []string  `json:"addressKinds,omitempty"` // of addresses
	MaxItems     int       `json:"maxItems,omitzero"`      // of addresses
}

// Limits gives the most characters or addresses that the field takes: the type's own limit, or else core's. One of them is 0,
// as no kind has both.
func (f Field) Limits() (length, items int) {
	switch f.Kind {
	case KindOfLine:
		return orElse(f.MaxLength, MaxLine), 0
	case KindOfText:
		return orElse(f.MaxLength, MaxText), 0
	case KindOfAddresses:
		return 0, orElse(f.MaxItems, MaxAddresses)
	}
	return f.MaxLength, f.MaxItems
}

func orElse(own, most int) int {
	if own == 0 {
		return most
	}
	return own
}

// FieldName is what a field is to core.
type FieldName string

// The fields.
const (
	FieldTo      FieldName = "to"
	FieldCc      FieldName = "cc"
	FieldBcc     FieldName = "bcc"
	FieldSubject FieldName = "subject"
	FieldText    FieldName = "text"
)

// FieldNames gives all the fields.
func FieldNames() []FieldName {
	return []FieldName{FieldTo, FieldCc, FieldBcc, FieldSubject, FieldText}
}

// FieldKind is what a person fills in, so that a client can show a field that it doesn't know.
type FieldKind string

// The kinds of field.
const (
	KindOfLine      FieldKind = "line"
	KindOfText      FieldKind = "text" // more than a line
	KindOfAddresses FieldKind = "addresses"
)

// kind is the only one that fits the field.
func (f FieldName) kind() FieldKind {
	switch f {
	case FieldTo, FieldCc, FieldBcc:
		return KindOfAddresses
	case FieldSubject:
		return KindOfLine
	case FieldText:
	}
	return KindOfText
}

// Format is the media type of a text.
type Format string

// The formats.
const (
	FormatPlain Format = "text/plain"
	FormatHTML  Format = "text/html"
)

// formRules checks a type's form, and gives the names of the phrases that it needs, and of those that it may have.
func formRules(m Manifest) (phrases, optional []string, err error) {
	c := m.Compose
	if c == nil {
		return nil, nil, nil
	}
	if c.Finish == FinishSend && m.Audience == AudienceAccount {
		return nil, nil, broken("/compose/finish", "save, as only the account sees a message of the type")
	}
	phrases = []string{PhraseCreate, PhraseFinish}
	had, kinds := map[FieldName]bool{}, map[string]bool{}
	for i, f := range c.Fields {
		path := fmt.Sprintf("/compose/fields/%d", i)
		if had[f.Field] {
			return nil, nil, broken(path+"/field", "another field than those before it")
		}
		had[f.Field] = true
		if err := fieldRules(path, f, m); err != nil {
			return nil, nil, err
		}
		optional = append(optional, PhraseField(f.Field))
		for _, kind := range f.AddressKinds {
			if !kinds[kind] {
				phrases = append(phrases, PhraseAddressKind(kind))
			}
			kinds[kind] = true
		}
	}
	if !had[FieldText] {
		return nil, nil, broken("/compose/fields", "text among them")
	}
	if c.Finish == FinishSend && !had[FieldTo] {
		return nil, nil, broken("/compose/fields", "to among them, as the type sends")
	}
	hasAll := len(kinds) == len(c.AddressFormats)
	for kind := range kinds {
		hasAll = hasAll && c.AddressFormats[kind] != ""
	}
	if !hasAll {
		return nil, nil, broken("/compose/addressFormats", "a format for each kind of address in the fields, and for no other")
	}
	return phrases, optional, nil
}

// fieldRules checks one field by itself.
func fieldRules(path string, f Field, m Manifest) error {
	if f.Kind != f.Field.kind() {
		return broken(path+"/kind", "a kind that fits: addresses for to, cc and bcc, line for subject, and text for text")
	}
	isAddresses, isText := f.Kind == KindOfAddresses, f.Kind == KindOfText
	if isAddresses && f.MaxLength != 0 || !isAddresses && (f.MaxItems != 0 || f.AddressKinds != nil) || !isText && f.Formats != nil {
		return broken(path, "no setting for another kind: addressKinds and maxItems are for addresses, maxLength for line and text, and formats for text")
	}
	switch {
	case isAddresses:
		return addressesRules(path, f, m)
	case isText:
		return textRules(path, f, m)
	case f.MaxLength > MaxLine:
		return broken(path+"/maxLength", "at most %d for a line", MaxLine)
	}
	return nil
}

func addressesRules(path string, f Field, m Manifest) error {
	if m.Compose.Finish != FinishSend {
		return broken(path+"/field", "only for a type that sends")
	}
	if len(f.AddressKinds) == 0 {
		return broken(path+"/addressKinds", "at least one")
	}
	for i, kind := range f.AddressKinds {
		place := fmt.Sprintf("%s/addressKinds/%d", path, i)
		if slices.Contains(f.AddressKinds[:i], kind) {
			return broken(place, "another kind than those before it")
		}
		if !slices.Contains(m.AddressKinds, kind) {
			return broken(place, "one of the type's addressKinds")
		}
	}
	return nil
}

func textRules(path string, f Field, m Manifest) error {
	if !slices.Contains(f.Formats, FormatPlain) {
		return broken(path+"/formats", "text/plain among them")
	}
	for i, format := range f.Formats {
		place := fmt.Sprintf("%s/formats/%d", path, i)
		if slices.Contains(f.Formats[:i], format) {
			return broken(place, "another format than those before it")
		}
		// Nothing can make HTML safe before it is saved, as none of the type's code runs.
		if format != FormatPlain && m.Compose.Finish == FinishSave {
			return broken(place, "only text/plain for a type that saves")
		}
	}
	return nil
}
