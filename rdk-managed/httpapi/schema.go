package httpapi

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// Schemas are the schemas of an API's document, compiled, by their names in its $defs.
type Schemas map[string]*jsonschema.Schema

// noLoader refuses every schema that is not in the document, so that nothing can make the
// library open a file or the network.
type noLoader struct{}

func (noLoader) Load(string) (any, error) {
	return nil, errors.New("a schema cannot refer to another document")
}

// dateTime is the format date-time as Go's time.Time has it. The library's own lets
// 23:59:60 and small letters through, and a value that has passed must not fail later.
var dateTime = &jsonschema.Format{Name: "date-time", Validate: func(v any) error {
	text, ok := v.(string)
	if !ok {
		return nil
	}
	var t time.Time
	return t.UnmarshalText([]byte(text))
}}

// Compile compiles a JSON Schema document whose $defs have a schema for each request and
// reply. rdk does the same when it makes the code, so an error here is a mistake in rdk.
func Compile(raw []byte) (Schemas, error) {
	const url = "urn:rdk:api"
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		return nil, fmt.Errorf("the API's schemas: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	c.DefaultDraft(jsonschema.Draft2020)
	// Without these two, the library only notes a format, or base64, and checks nothing.
	c.AssertFormat()
	c.AssertContent()
	c.RegisterFormat(dateTime)
	if err := c.AddResource(url, doc); err != nil {
		return nil, fmt.Errorf("the API's schemas: %w", err)
	}
	root, _ := doc.(map[string]any)
	defs, _ := root["$defs"].(map[string]any)
	out := Schemas{}
	for name := range defs {
		if out[name], err = c.Compile(url + "#/$defs/" + name); err != nil {
			return nil, fmt.Errorf("the API's schemas: %w", err)
		}
	}
	return out, nil
}

// inner is the schema with the type that s stands for, through its references. A schema
// that can be null beside a reference is an anyOf of the two.
func inner(s *jsonschema.Schema) (of *jsonschema.Schema, nullable bool) {
	for s.Types == nil {
		switch {
		case len(s.AnyOf) > 0:
			s, nullable = s.AnyOf[0], true
		case s.Ref != nil:
			s = s.Ref
		default:
			return s, true // anything fits
		}
	}
	return s, nullable || slices.Contains(s.Types.ToStrings(), "null")
}

func isType(s *jsonschema.Schema, name string) bool {
	return s.Types != nil && slices.Contains(s.Types.ToStrings(), name)
}

func defaultOf(s *jsonschema.Schema) *any {
	for s.Default == nil && (s.Ref != nil || len(s.AnyOf) > 0) {
		if s.Ref != nil {
			s = s.Ref
		} else {
			s = s.AnyOf[0]
		}
	}
	return s.Default
}

// fit makes of a value what its Go type can take. It checks nothing.
//
// Fields that the document does not have are left out: encoding/json takes a name in other
// capitals for the same field, so an unknown IDS would replace the ids that was checked.
// Defaults are filled in. An integer such as 1.0 becomes 1. And in a reply, a nil slice or
// map of Go becomes an empty one if it cannot be null.
func fit(s *jsonschema.Schema, value any) any {
	fitted, _ := fitAndCount(s, value)
	return fitted
}

// fitAndCount is fit, and reports whether an object has fewer fields than it must have, now
// that those that the document does not have are gone.
func fitAndCount(s *jsonschema.Schema, value any) (fitted any, few bool) {
	each := func(s *jsonschema.Schema, value any) any {
		out, less := fitAndCount(s, value)
		few = few || less
		return out
	}
	s, nullable := inner(s)
	switch v := value.(type) {
	case nil:
		if !nullable && isType(s, "array") {
			return []any{}, few
		}
		if !nullable && isType(s, "object") && len(s.Properties) == 0 {
			return map[string]any{}, few
		}
	case []any:
		if s.Items2020 != nil {
			for i := range v {
				v[i] = each(s.Items2020, v[i])
			}
		}
	case map[string]any:
		if len(s.Properties) == 0 {
			if of, ok := s.AdditionalProperties.(*jsonschema.Schema); ok {
				for name := range v {
					v[name] = each(of, v[name])
				}
			}
			return v, few
		}
		out := make(map[string]any, len(s.Properties))
		for name, p := range s.Properties {
			if field, there := v[name]; there {
				out[name] = each(p, field)
			} else if d := defaultOf(p); d != nil {
				out[name] = each(p, *d)
			}
		}
		return out, few || s.MinProperties != nil && len(out) < *s.MinProperties
	case json.Number:
		if isType(s, "integer") && strings.ContainsAny(v.String(), ".eE") {
			if whole, ok := new(big.Rat).SetString(v.String()); ok && whole.IsInt() {
				return json.Number(whole.Num().String()), few
			}
		}
	}
	return value, few
}

// round makes each number of a value that is a float64 in Go what that float64 has, before
// the check: 9007199254740993 becomes 9007199254740992, which can be below the least that is
// allowed. The value may be anything, and what does not fit its schema stays as it is.
func round(s *jsonschema.Schema, value any) any {
	if s == nil {
		return value
	}
	s, _ = inner(s)
	switch v := value.(type) {
	case []any:
		for i := range v {
			v[i] = round(s.Items2020, v[i])
		}
	case map[string]any:
		each, _ := s.AdditionalProperties.(*jsonschema.Schema)
		for name := range v {
			if p, known := s.Properties[name]; known {
				v[name] = round(p, v[name])
			} else {
				v[name] = round(each, v[name])
			}
		}
	case json.Number:
		if f, err := v.Float64(); err == nil && isType(s, "number") {
			return json.Number(strconv.FormatFloat(f, 'g', -1, 64))
		}
	}
	return value
}

// maxFound is how many mistakes are reported of one request.
const maxFound = 20

// explain says what is wrong with a value, from the library's error. That error's own text
// has the caller's values in it, and so have its fields named Got: neither may be used. All
// that is said here comes from the schema. Places are the parts of the request by the names
// that the schema of a request has for them.
func explain(s *jsonschema.Schema, err error, places map[string]FieldDetail) []FieldDetail {
	var top *jsonschema.ValidationError
	if !errors.As(err, &top) {
		return []FieldDetail{{Detail: "cannot be checked"}}
	}
	var out []FieldDetail
	var add func(e *jsonschema.ValidationError)
	add = func(e *jsonschema.ValidationError) {
		if len(out) >= maxFound {
			return
		}
		switch k := e.ErrorKind.(type) {
		case *kind.Schema, *kind.Group, *kind.Reference, *kind.AllOf:
			for _, c := range e.Causes {
				add(c)
			}
		case *kind.AnyOf: // a schema or null: the first says more
			if len(e.Causes) > 0 {
				add(e.Causes[0])
			}
		case *kind.Required:
			for _, name := range k.Missing {
				place := locate(s, append(slices.Clone(e.InstanceLocation), name), places)
				place.Detail = "is missing"
				out = append(out, place)
			}
		default:
			place := locate(s, e.InstanceLocation, places)
			place.Detail = detail(e.ErrorKind)
			out = append(out, place)
		}
	}
	add(top)
	// The library goes through objects in no order.
	slices.SortFunc(out, func(a, b FieldDetail) int {
		return cmp.Or(cmp.Compare(a.In, b.In), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Detail, b.Detail))
	})
	return out[:min(len(out), maxFound)]
}

// locate names a place in a request with the document's names. A name that the caller
// chose, in a map, is a star.
func locate(s *jsonschema.Schema, tokens []string, places map[string]FieldDetail) FieldDetail {
	if len(tokens) == 0 {
		return FieldDetail{}
	}
	out := places[tokens[0]]
	s, _ = inner(s)
	s = s.Properties[tokens[0]]
	for _, token := range tokens[1:] {
		var next *jsonschema.Schema
		name := "*"
		if s != nil {
			s, _ = inner(s)
			if p, known := s.Properties[token]; known {
				next, name = p, strings.NewReplacer("~", "~0", "/", "~1").Replace(token)
			} else if _, err := strconv.Atoi(token); err == nil && isType(s, "array") {
				next, name = s.Items2020, token
			} else {
				next, _ = s.AdditionalProperties.(*jsonschema.Schema)
			}
		}
		out.Name += "/" + name
		s = next
	}
	return out
}

// detail is what is wrong with a value.
func detail(k jsonschema.ErrorKind) string {
	switch k := k.(type) {
	case *kind.Type:
		return "must be of the type " + strings.Join(k.Want, " or ")
	case *kind.Enum:
		if len(k.Want) > 10 {
			return "must be one of the values in the API's document"
		}
		values := make([]string, len(k.Want))
		for i, w := range k.Want {
			values[i] = fmt.Sprint(w)
			if w == nil {
				values[i] = "null"
			}
		}
		return "must be one of: " + strings.Join(values, ", ")
	case *kind.Format:
		return "must be a valid " + k.Want
	case *kind.ContentEncoding:
		return "must be valid " + k.Want
	case *kind.Pattern:
		return "must match the pattern " + k.Want
	case *kind.MinLength:
		return fmt.Sprintf("must have at least %d characters", k.Want)
	case *kind.MaxLength:
		return fmt.Sprintf("must have at most %d characters", k.Want)
	case *kind.MinItems:
		return fmt.Sprintf("must have at least %d items", k.Want)
	case *kind.MaxItems:
		return fmt.Sprintf("must have at most %d items", k.Want)
	case *kind.UniqueItems:
		return "must not have the same item twice"
	case *kind.MinProperties:
		return fmt.Sprintf("must have at least %d fields", k.Want)
	case *kind.MaxProperties:
		return fmt.Sprintf("must have at most %d fields", k.Want)
	case *kind.AdditionalProperties:
		return "has a field that is not in the API's document"
	case *kind.Minimum:
		return "must be at least " + number(k.Want)
	case *kind.Maximum:
		return "must be at most " + number(k.Want)
	case *kind.ExclusiveMinimum:
		return "must be more than " + number(k.Want)
	case *kind.ExclusiveMaximum:
		return "must be less than " + number(k.Want)
	case *kind.MultipleOf:
		return "must be a multiple of " + number(k.Want)
	}
	// Also for whatever a later version of the library adds.
	return "is not what the API's document says"
}

func number(r *big.Rat) string {
	if r.IsInt() {
		return r.Num().String()
	}
	f, _ := r.Float64()
	return strconv.FormatFloat(f, 'g', -1, 64)
}
