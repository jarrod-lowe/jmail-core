package manifest

import (
	"encoding/json/v2"
	"reflect"
	"strconv"
	"testing"
)

func good() Manifest {
	return Manifest{
		Module: "order", ContractVersion: 1, Version: 3,
		Args:      []Arg{{Key: "message", Type: Type{Kind: Message}, Reads: []Part{Subject, HTML}, Needed: true}},
		Variables: []Variable{{Key: "isOrder", Type: Type{Kind: YesNo}}, {Key: "status", Type: Type{Kind: Choice, Values: []string{"placed", "sent"}}}},
	}
}

func TestCheck(t *testing.T) {
	if err := good().Check(); err != nil {
		t.Errorf("a good one is refused: %v", err)
	}
	more := good()
	more.Args = append(more.Args, Arg{Key: "until", Type: Type{Kind: Moment}})
	if err := more.Check(); err != nil {
		t.Errorf("one with an arg that isn't needed is refused: %v", err)
	}
	for name, change := range map[string]func(*Manifest){
		"no name":                 func(m *Manifest) { m.Module = "" },
		"a name with a dot":       func(m *Manifest) { m.Module = "a.b" },
		"a name with a capital":   func(m *Manifest) { m.Module = "Order" },
		"a name that is taken":    func(m *Manifest) { m.Module = "trigger" },
		"a name for a user's own": func(m *Manifest) { m.Module = "my-order" },
		"another contract":        func(m *Manifest) { m.ContractVersion = 2 },
		"no version":              func(m *Manifest) { m.Version = 0 },
		"an unknown kind":         func(m *Manifest) { m.Variables[0].Kind = "colour" },
		"an arg of no kind":       func(m *Manifest) { m.Args[0].Kind = "" },
		"a part that there isn't": func(m *Manifest) { m.Args[0].Reads[0] = "from" },
		"a part twice":            func(m *Manifest) { m.Args[0].Reads[0] = HTML },
		"a part of a text":        func(m *Manifest) { m.Args[0].Kind = Text },
		"an arg twice":            func(m *Manifest) { m.Args = append(m.Args, m.Args[0]) },
		"a variable twice":        func(m *Manifest) { m.Variables[1].Key = "isOrder" },
		"a bad key":               func(m *Manifest) { m.Variables[0].Key = "is.order" },
		"a choice of nothing":     func(m *Manifest) { m.Variables[1].Values = nil },
		"a choice of empty text":  func(m *Manifest) { m.Variables[1].Values = []string{""} },
		"a value twice":           func(m *Manifest) { m.Variables[1].Values = []string{"a", "b", "a"} },
		"a text with choices":     func(m *Manifest) { m.Variables[1].Kind = Text },
		"too many variables": func(m *Manifest) {
			for n := range 19 {
				m.Variables = append(m.Variables, Variable{Key: "v" + strconv.Itoa(n), Type: Type{Kind: Text}})
			}
		},
		"too many args": func(m *Manifest) {
			for n := range 10 {
				m.Args = append(m.Args, Arg{Key: "a" + strconv.Itoa(n), Type: Type{Kind: Text}, Needed: true})
			}
		},
	} {
		m := good()
		change(&m)
		if m.Check() == nil {
			t.Errorf("%s: it isn't refused", name)
		}
	}
}

// It is written as MODULES.md has it, so that a module in another repo can send one.
func TestTheWrittenForm(t *testing.T) {
	var got Manifest
	err := json.Unmarshal([]byte(`{"module":"order","contractVersion":1,"version":3,"args":[{"key":"message","kind":"message","reads":["subject","html"],"needed":true}],
		"variables":[{"key":"isOrder","kind":"yesNo"},{"key":"status","kind":"choice","values":["placed","sent"]}]}`), &got)
	if err != nil || !reflect.DeepEqual(got, good()) {
		t.Errorf("it is read as %+v: %v", got, err)
	}
}
