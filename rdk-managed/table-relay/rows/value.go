// Package rows is what the relay knows of rows: which changes give an event, and what the event
// has in it. It reads the settings that rdk apply wrote, and the copies of a row as DynamoDB
// sends them. rdk apply uses the same types to write those settings.
//
// Nothing here puts a value of a row in an error, as errors end up in logs.
package rows

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The types of a value in DynamoDB, as it writes them.
const (
	Text      = "S"
	Number    = "N"
	Bool      = "BOOL"
	Null      = "NULL"
	Binary    = "B"
	Map       = "M"
	List      = "L"
	TextSet   = "SS"
	NumberSet = "NS"
	BinarySet = "BS"
)

// Value is one value of a row, with its type.
type Value struct {
	Type string
	// Text is what a text, a number and a binary value hold. A number is as DynamoDB wrote it,
	// and a binary value is in base64.
	Text  string
	True  bool
	Items []Value // of a list or a set
	Map   map[string]Value
}

// UnmarshalJSON reads a value in DynamoDB's own form, such as {"S": "NZ"}.
func (v *Value) UnmarshalJSON(raw []byte) error {
	var one map[string]json.RawMessage
	if json.Unmarshal(raw, &one) != nil || len(one) != 1 {
		return unreadable("a value is not in DynamoDB's form")
	}
	for kind, inner := range one {
		*v = Value{Type: kind}
		var err error
		switch kind {
		case Text, Binary:
			err = json.Unmarshal(inner, &v.Text)
		case Number:
			err = json.Unmarshal(inner, &v.Text)
			if err == nil && !isNumber(v.Text) {
				err = errors.New("not a number")
			}
		case Bool:
			err = json.Unmarshal(inner, &v.True)
		case Null:
		case Map:
			err = json.Unmarshal(inner, &v.Map)
		case List:
			err = json.Unmarshal(inner, &v.Items)
		case TextSet, NumberSet, BinarySet:
			var items []string
			err = json.Unmarshal(inner, &items)
			for _, item := range items {
				if kind == NumberSet && !isNumber(item) {
					err = errors.New("not a number")
				}
				v.Items = append(v.Items, Value{Type: kind[:len(kind)-1], Text: item})
			}
		default:
			// What a type that DynamoDB adds one day means is not known.
			return unreadable(fmt.Sprintf("a value has the type %q, which this version of rdk does not know", clip(kind)))
		}
		if err != nil {
			// Not err itself, which can have what was read.
			return unreadable("a value of the type " + kind + " is not in DynamoDB's form")
		}
	}
	return nil
}

// clip keeps what should be the short name of a type short.
func clip(s string) string {
	if len(s) > 4 {
		return s[:4] + "..."
	}
	return s
}

// MarshalJSON writes a value of the settings: a text, a number, or true or false.
func (v Value) MarshalJSON() ([]byte, error) {
	switch v.Type {
	case Text, Number:
		return json.Marshal(map[string]string{v.Type: v.Text})
	case Bool:
		return json.Marshal(map[string]bool{v.Type: v.True})
	}
	return nil, fmt.Errorf("no settings have a value of the type %s", v.Type)
}

// at is what a field of a row holds, or nil if the row does not have it. The path goes from a
// field into the fields that it has.
func at(row map[string]Value, path []string) *Value {
	v := Value{Type: Map, Map: row}
	for _, name := range path {
		next, ok := v.Map[name]
		if !ok {
			return nil
		}
		v = next
	}
	return &v
}

// same reports whether two values are equal, where neither may be there. The order in a set
// means nothing.
func same(a, b *Value) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Type != b.Type || a.True != b.True || len(a.Items) != len(b.Items) {
		return false
	}
	switch a.Type {
	case Number:
		return compare(a.Text, b.Text) == 0
	case Map:
		return maps.EqualFunc(a.Map, b.Map, func(x, y Value) bool { return same(&x, &y) })
	case TextSet, NumberSet, BinarySet:
		x, y := slices.Clone(a.Items), slices.Clone(b.Items)
		byText := func(p, q Value) int { return strings.Compare(p.Text, q.Text) }
		slices.SortFunc(x, byText)
		slices.SortFunc(y, byText)
		return slices.EqualFunc(x, y, func(p, q Value) bool { return same(&p, &q) })
	}
	return a.Text == b.Text && slices.EqualFunc(a.Items, b.Items, func(p, q Value) bool { return same(&p, &q) })
}

// write adds the value to an event, as plain JSON. A set is a list.
func (v Value) write(out *strings.Builder) {
	switch v.Type {
	case Text, Binary:
		writeText(out, v.Text)
	case Number:
		out.WriteString(v.Text) // as DynamoDB wrote it, so that nothing is rounded
	case Bool:
		fmt.Fprint(out, v.True)
	case Null:
		out.WriteString("null")
	case Map:
		out.WriteByte('{')
		for i, name := range slices.Sorted(maps.Keys(v.Map)) {
			if i > 0 {
				out.WriteByte(',')
			}
			writeText(out, name)
			out.WriteByte(':')
			v.Map[name].write(out)
		}
		out.WriteByte('}')
	default:
		out.WriteByte('[')
		for i, item := range v.Items {
			if i > 0 {
				out.WriteByte(',')
			}
			item.write(out)
		}
		out.WriteByte(']')
	}
}

// writeText writes a text as JSON. SQS takes neither of the last two characters that the replacer
// has, not even in a message that is JSON.
func writeText(out *strings.Builder, s string) {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(s) // cannot fail for a string
	out.WriteString(forSQS.Replace(strings.TrimSuffix(b.String(), "\n")))
}

var forSQS = strings.NewReplacer("\ufffe", `\ufffe`, "\uffff", `\uffff`)
