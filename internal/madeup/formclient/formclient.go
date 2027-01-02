// Package formclient is a made-up client, for tests. It makes the form of a type from what core's API says, and it knows
// nothing else: no name of a type, no limit, and no word. So it mustn't import contract.
package formclient

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// startup has the parts of GET /v1/startup that a form needs.
type startup struct {
	Accounts []struct {
		ID    string `json:"id"`
		Types []struct {
			Type   string `json:"type"`
			Create bool   `json:"create"`
			Why    string `json:"why"`
		} `json:"types"`
	} `json:"accounts"`
	Types []struct {
		Type    string `json:"type"`
		Compose *form  `json:"compose"`
	} `json:"types"`
}

type form struct {
	Finish         string            `json:"finish"`
	Attachments    bool              `json:"attachments"`
	Fields         []field           `json:"fields"`
	AddressFormats map[string]string `json:"addressFormats"`
}

type field struct {
	Field        string   `json:"field"`
	Kind         string   `json:"kind"`
	Required     bool     `json:"required"`
	MaxLength    int      `json:"maxLength"`
	Formats      []string `json:"formats"`
	AddressKinds []string `json:"addressKinds"`
	MaxItems     int      `json:"maxItems"`
}

// words has the parts of GET /v1/words that a form needs.
type words struct {
	Core  map[string]string            `json:"core"`
	Types map[string]map[string]string `json:"types"`
}

// Form writes out the form of a type in an account, a line for each part, from the bodies of the two replies. It fails if
// anything that a form needs isn't in them.
func Form(startupBody, wordsBody []byte, account, kind string) (string, error) {
	var s startup
	var w words
	if json.Unmarshal(startupBody, &s) != nil || json.Unmarshal(wordsBody, &w) != nil {
		return "", errors.New("a reply isn't as the client expects") // the cause could have a value in it
	}
	p := &page{core: w.Core, own: w.Types[kind]}
	for _, t := range s.Types {
		if t.Type == kind && t.Compose != nil {
			p.say("[%s]", p.phrase("create"))
			p.form(*t.Compose)
			p.say("[%s]", p.phrase("finish"))
		}
	}
	if len(p.lines) == 0 {
		return "", errors.New("the type has no form")
	}
	for _, a := range s.Accounts {
		for _, t := range a.Types {
			if a.ID != account || t.Type != kind {
				continue
			}
			if !t.Create {
				p.say("%s", p.phrase("why."+t.Why))
			}
			return strings.Join(p.lines, "\n"), errors.Join(p.missing...)
		}
	}
	return "", errors.New("the account doesn't say whether it can create one")
}

type page struct {
	core, own map[string]string
	lines     []string
	missing   []error
}

func (p *page) say(format string, parts ...any) {
	p.lines = append(p.lines, fmt.Sprintf(format, parts...))
}

// phrase is the type's own, or else core's.
func (p *page) phrase(name string) string {
	if text := p.own[name]; text != "" {
		return text
	}
	if text := p.core[name]; text != "" {
		return text
	}
	p.missing = append(p.missing, fmt.Errorf("there is no phrase %s", name))
	return name
}

func (p *page) form(f form) {
	if !slices.Contains([]string{"save", "send"}, f.Finish) {
		p.missing = append(p.missing, errors.New("the client doesn't know what finishing it does"))
	}
	for _, one := range f.Fields {
		name := p.phrase("field." + one.Field)
		if one.Required {
			name += " (required)"
		}
		switch one.Kind {
		case "line":
			p.say("%s: a line of at most %d", name, p.limit(one.Field, one.MaxLength))
		case "text":
			p.say("%s: a text of at most %d, in %s", name, p.limit(one.Field, one.MaxLength), strings.Join(one.Formats, " or "))
		case "addresses":
			var kinds []string
			for _, kind := range one.AddressKinds {
				kinds = append(kinds, fmt.Sprintf("%s (%s)", p.phrase("addressKind."+kind), f.AddressFormats[kind]))
			}
			p.say("%s: at most %d of %s", name, p.limit(one.Field, one.MaxItems), strings.Join(kinds, " or "))
		default:
			p.missing = append(p.missing, fmt.Errorf("the client can't show the field %s", one.Field))
		}
	}
	if f.Attachments {
		p.say("and files")
	}
}

func (p *page) limit(name string, most int) int {
	if most == 0 {
		p.missing = append(p.missing, fmt.Errorf("the field %s has no limit", name))
	}
	return most
}

// Of madeuptype's two types with a form, this is what Form gives in English.
const (
	OfSample = `[Write a made-up message]
To (required): at most 50 of Made-up address (idn-email)
Cc: at most 50 of Made-up address (idn-email)
Bcc: at most 50 of Made-up address (idn-email)
Subject: a line of at most 200
Text: a text of at most 50000, in text/plain or text/html
and files
[Send made-up message]
You can't create one of these yet.`
	OfNote = `[Write a made-up note]
What the note says (required): a text of at most 10000, in text/plain
[Save made-up note]`
)
