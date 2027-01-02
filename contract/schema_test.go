package contract

import (
	"encoding/json/jsontext"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestTypesMatchSchemas fails if a type and its schema differ: a field that only one has, its JSON
// type, whether it can be left out, or the values of an enum. Limits are only in the schemas.
func TestTypesMatchSchemas(t *testing.T) {
	c := comparer{t, stringConstants(t)}
	c.compare("envelope", reflect.TypeFor[Envelope](), envelopeSchema, envelopeSchema)
	c.compare("content", reflect.TypeFor[Content](), contentSchema, contentSchema)
	c.compare("manifest", reflect.TypeFor[Manifest](), manifestSchema, manifestSchema)
	for _, s := range []*schema{envelopeSchema, contentSchema, manifestSchema} {
		if v := s.Properties["contractVersion"].Const; v == nil || *v != Version {
			t.Errorf("%s: contractVersion is not Version, %d", s.Title, Version)
		}
	}
}

type comparer struct {
	*testing.T
	constants map[string][]string
}

func (c comparer) compare(path string, typ reflect.Type, s, root *schema) {
	c.Helper()
	if s.Ref != "" {
		s = root.Defs[strings.TrimPrefix(s.Ref, "#/$defs/")]
	}
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if len(s.Type) != 1 {
		c.Errorf("%s: the schema must give one type, as a Go field has one", path)
		return
	}
	is := func(ok bool) {
		c.Helper()
		if !ok {
			c.Errorf("%s: the schema says %s, and the Go type is %s", path, s.Type[0], typ)
		}
	}
	switch s.Type[0] {
	case "object":
		switch {
		case s.AdditionalProperties == nil && s.Properties == nil:
			is(typ == reflect.TypeFor[jsontext.Value]())
		case typ.Kind() == reflect.Struct:
			c.compareFields(path, typ, s, root)
		case typ == reflect.TypeFor[map[string]any]():
			is(s.AdditionalProperties != nil)
		case typ.Kind() == reflect.Map && s.AdditionalProperties != nil:
			if other := s.AdditionalProperties.schema; other != nil {
				c.compare(path+".*", typ.Elem(), other, root)
			}
			for name, property := range s.Properties {
				c.compare(path+"."+name, typ.Elem(), property, root)
			}
		default:
			is(false)
		}
	case "array":
		if typ.Kind() != reflect.Slice {
			is(false)
			return
		}
		c.compare(path+"[]", typ.Elem(), s.Items, root)
	case "string":
		if s.Format == "date-time" {
			is(typ == reflect.TypeFor[time.Time]())
			return
		}
		is(typ.Kind() == reflect.String)
		var constants []string
		if typ != reflect.TypeFor[string]() {
			constants = c.constants[typ.Name()]
		}
		if want := slices.Sorted(slices.Values(s.Enum)); !slices.Equal(want, constants) {
			c.Errorf("%s: the schema's enum is %q, and the constants of %s are %q", path, want, typ, constants)
		}
	case "integer":
		is(typ == reflect.TypeFor[int]())
	case "boolean":
		is(typ == reflect.TypeFor[bool]())
	default:
		c.Errorf("%s: this test does not know the type %s", path, s.Type[0])
	}
}

func (c comparer) compareFields(path string, typ reflect.Type, s, root *schema) {
	c.Helper()
	left := maps.Clone(s.Properties)
	for i := range typ.NumField() {
		field := typ.Field(i)
		name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
		at := path + "." + name
		property, ok := left[name]
		if !ok {
			c.Errorf("%s: the Go field %s is not in the schema", at, field.Name)
			continue
		}
		delete(left, name)
		optional := options == "omitempty" || options == "omitzero"
		if required := slices.Contains(s.Required, name); required == optional || options != "" && !optional {
			c.Errorf("%s: required is %t in the schema, and the Go field's options are %q", at, required, options)
		}
		c.compare(at, field.Type, property, root)
	}
	for name := range left {
		c.Errorf("%s.%s: it is in the schema, and there is no Go field for it", path, name)
	}
}

// stringConstants gives the values of the constants of each named type, sorted.
func stringConstants(t *testing.T) map[string][]string {
	t.Helper()
	var decls []ast.Decl
	for _, name := range []string{"contract.go", "manifest.go", "compose.go"} {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		decls = append(decls, file.Decls...)
	}
	found := map[string][]string{}
	for _, decl := range decls {
		group, ok := decl.(*ast.GenDecl)
		if !ok || group.Tok != token.CONST {
			continue
		}
		for _, spec := range group.Specs {
			constant := spec.(*ast.ValueSpec)
			typ, ok := constant.Type.(*ast.Ident)
			if !ok {
				continue
			}
			value, err := strconv.Unquote(constant.Values[0].(*ast.BasicLit).Value)
			if err != nil {
				t.Fatal(err)
			}
			found[typ.Name] = append(found[typ.Name], value)
			slices.Sort(found[typ.Name])
		}
	}
	return found
}

func TestSchemasAreGivenAsCopies(t *testing.T) {
	for _, give := range []func() []byte{EnvelopeSchema, ContentSchema, ManifestSchema} {
		give()[0] = 'x'
		if give()[0] != '{' {
			t.Error("a caller can change the schema")
		}
	}
}

// A keyword that this package doesn't know must not be ignored, as its rule wouldn't be checked.
func TestLoadRefusesWhatItCannotCheck(t *testing.T) {
	for name, text := range map[string]string{
		"unknown keyword":         `{"type": "string", "contentEncoding": "base64"}`,
		"unknown keyword, deeper": `{"properties": {"a": {"items": {"not": {}}}}}`,
		"unknown keyword in defs": `{"$defs": {"a": {"minItems": 1}}}`,
		"schema that is a no":     `{"items": false}`,
		"schema that is a yes":    `{"additionalProperties": true}`,
		"unknown keyword, others": `{"additionalProperties": {"not": {}}}`,
		"ref to nothing, others":  `{"additionalProperties": {"$ref": "#/$defs/none"}}`,
		"required, not in ref":    `{"$ref": "#/$defs/a", "$defs": {"a": {}}, "required": ["b"]}`,
		"schema that is null":     `{"properties": {"a": null}}`,
		"unknown type":            `{"type": "text"}`,
		"unknown format":          `{"format": "uri"}`,
		"bad pattern":             `{"pattern": "("}`,
		"ref to nothing":          `{"items": {"$ref": "#/$defs/none"}}`,
		"ref to a file":           `{"$ref": "other.json"}`,
		"required, not described": `{"properties": {"a": {}}, "required": ["b"]}`,
		"const that is text":      `{"const": "a"}`,
		"enum of numbers":         `{"enum": [1]}`,
	} {
		if _, err := load([]byte(text)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
