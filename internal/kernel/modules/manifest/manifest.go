// Package manifest is what a module says about itself: what a rule gives it, and what it gives back. "The manifest" in
// MODULES.md describes it, and what is left out here so far. A module needs nothing else of core's to say this.
package manifest

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Version is the contractVersion of this form.
const Version = 1

// The most that a manifest can have, as API documents and MODULES.md say.
const (
	maxArgs      = 10
	maxVariables = 20
)

// Manifest is what one module says.
type Manifest struct {
	Module          string     `json:"module"` // its name
	ContractVersion int        `json:"contractVersion"`
	Version         int        `json:"version"` // goes up when its answers might change
	Args            []Arg      `json:"args"`
	Variables       []Variable `json:"variables"`
}

// Arg is something that a rule gives the module. One that isn't Needed can be left out. But if a rule gives one that is then
// missing, the module isn't called, as with any other.
type Arg struct {
	Key string `json:"key"`
	Type
	Reads  []Part `json:"reads,omitempty"` // only for a message, and only if the module gets no more than these of it
	Needed bool   `json:"needed"`
}

// Part is something of a message that a module can ask for.
type Part string

// The parts so far. The message module gives rules the first, and no module gives them the last.
const (
	Subject   Part = "subject"
	PlainText Part = "text" // without quotes and signatures
	HTML      Part = "html" // what a client can show, if the message has it
)

var parts = []Part{Subject, PlainText, HTML}

// Parts are what a module got of a message, of those that it asked for. One that the message hasn't is empty.
type Parts map[Part]string

// Variable is a value that the module gives. It can be missing.
type Variable struct {
	Key string `json:"key"`
	Type
}

// Type is what a value can be. Only a choice has values, which are all that it can be.
type Type struct {
	Kind   Kind     `json:"kind"`
	Values []string `json:"values,omitempty"`
}

// Kind is what sort of thing a value is.
type Kind string

// The kinds so far.
const (
	Message Kind = "message"
	Thread  Kind = "thread"
	Place   Kind = "place"
	Labels  Kind = "labels" // a list
	Text    Kind = "text"   // an address too
	Texts   Kind = "texts"  // a list
	// AddressOrList is one address as Text, or a list of them as Texts. Only an argument is of this kind.
	AddressOrList Kind = "addressOrList"
	Number        Kind = "number"
	YesNo         Kind = "yesNo"
	Choice        Kind = "choice" // one of a few texts
	About         Kind = "about"  // a contract.About, which only a module can give
	Moment        Kind = "moment" // a time.Time, which only a module or an event can give
)

var kinds = []Kind{Message, Thread, Place, Labels, Text, Texts, AddressOrList, Number, YesNo, Choice, About, Moment}

var (
	name = regexp.MustCompile(`^[a-z][A-Za-z0-9-]{0,39}$`)
	key  = regexp.MustCompile(`^[a-z][A-Za-z0-9]{0,39}$`)
)

// IsReserved says whether no module can have this name, as values that none gives can have it in front.
func IsReserved(name string) bool {
	return slices.Contains([]string{"my", "trigger", "joinThread"}, name) || strings.HasPrefix(name, "my-")
}

// IsKey says whether the name of an argument or of a value can be written so.
func IsKey(name string) bool { return key.MatchString(name) }

// Check gives all that is wrong with a manifest, or nil.
func (m Manifest) Check() error {
	var found []error
	wrong := func(format string, args ...any) { found = append(found, fmt.Errorf(format, args...)) }
	if !name.MatchString(m.Module) {
		wrong("the name isn't written as one is")
	}
	if IsReserved(m.Module) {
		wrong("the name is taken")
	}
	if m.ContractVersion != Version {
		wrong("the contractVersion isn't %d", Version)
	}
	if m.Version < 1 {
		wrong("there is no version")
	}
	if len(m.Args) > maxArgs || len(m.Variables) > maxVariables {
		wrong("it has more than %d args or %d variables", maxArgs, maxVariables)
	}
	check := func(what, called string, is Type, had map[string]bool) {
		if !key.MatchString(called) || had[called] {
			wrong("%s %q: the key isn't written as one is, or is there twice", what, called)
		}
		had[called] = true
		if err := is.check(); err != nil {
			wrong("%s %q: %w", what, called, err)
		}
	}
	args, variables := map[string]bool{}, map[string]bool{}
	for _, a := range m.Args {
		check("arg", a.Key, a.Type, args)
		if !areParts(a) {
			wrong("arg %q: it reads what there isn't, or something twice, or isn't a message", a.Key)
		}
	}
	for _, v := range m.Variables {
		check("variable", v.Key, v.Type, variables)
	}
	return errors.Join(found...)
}

func areParts(a Arg) bool {
	for i, part := range a.Reads {
		if !slices.Contains(parts, part) || slices.Contains(a.Reads[:i], part) {
			return false
		}
	}
	return len(a.Reads) == 0 || a.Kind == Message
}

func (t Type) check() error {
	values := slices.Sorted(slices.Values(t.Values))
	switch {
	case !slices.Contains(kinds, t.Kind):
		return fmt.Errorf("there is no kind %q", t.Kind)
	case (t.Kind == Choice) != (len(values) > 0):
		return errors.New("a choice has values, and nothing else does")
	case slices.Contains(values, "") || len(slices.Compact(slices.Clone(values))) < len(values):
		return errors.New("a value is empty, or is there twice")
	}
	return nil
}
