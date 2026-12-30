package contract

import (
	"bytes"
	_ "embed"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed schemas/v1/envelope.json
var envelopeJSON []byte

//go:embed schemas/v1/content.json
var contentJSON []byte

//go:embed schemas/v1/manifest.json
var manifestJSON []byte

var (
	envelopeSchema = mustLoad(envelopeJSON)
	contentSchema  = mustLoad(contentJSON)
	manifestSchema = mustLoad(manifestJSON)
)

// EnvelopeSchema gives the JSON Schema of an envelope.
func EnvelopeSchema() []byte { return bytes.Clone(envelopeJSON) }

// ContentSchema gives the JSON Schema of content.json.
func ContentSchema() []byte { return bytes.Clone(contentJSON) }

// ManifestSchema gives the JSON Schema of a type's manifest.
func ManifestSchema() []byte { return bytes.Clone(manifestJSON) }

// schema is a JSON Schema (2020-12) that uses only these keywords. load refuses any other, so a rule can't
// be written down and then not checked. The module in schematest compares this with a full validator.
type schema struct {
	Dialect     string             `json:"$schema"`
	ID          string             `json:"$id"`
	Title       string             `json:"title"`
	Description string             `json:"description"`
	Defs        map[string]*schema `json:"$defs"`
	Ref         string             `json:"$ref"` // only #/$defs/<name>

	Type  types    `json:"type"`
	Const *int     `json:"const"` // only a whole number
	Enum  []string `json:"enum"`

	MinLength *int   `json:"minLength"`
	MaxLength *int   `json:"maxLength"`
	Pattern   string `json:"pattern"`
	Format    string `json:"format"` // only date-time

	Minimum *float64 `json:"minimum"`
	Maximum *float64 `json:"maximum"`

	Items    *schema `json:"items"`
	MaxItems *int    `json:"maxItems"`

	Required             []string            `json:"required"`
	Properties           map[string]*schema  `json:"properties"`
	AdditionalProperties *additional         `json:"additionalProperties"`
	PropertyNames        *schema             `json:"propertyNames"`
	MaxProperties        *int                `json:"maxProperties"`
	DependentRequired    map[string][]string `json:"dependentRequired"`

	target  *schema // what Ref leads to
	pattern *regexp.Regexp
}

// additional is the keyword additionalProperties: a schema for each property that has none of its own, or false if
// there may be no others.
type additional struct {
	schema *schema // nil for false
}

func (a *additional) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	if d.PeekKind() == jsontext.KindFalse {
		return d.SkipValue()
	}
	return json.UnmarshalDecode(d, &a.schema)
}

// types is the keyword type, which is one name or a list of them.
type types []string

func (t *types) UnmarshalJSON(data []byte) error {
	var one string
	if json.Unmarshal(data, &one) == nil {
		*t = types{one}
		return nil
	}
	return json.Unmarshal(data, (*[]string)(t))
}

func mustLoad(data []byte) *schema {
	s, err := load(data)
	if err != nil {
		panic("contract: a schema can't be used: " + err.Error())
	}
	return s
}

func load(data []byte) (*schema, error) {
	s := new(schema)
	if err := json.Unmarshal(data, s, json.RejectUnknownMembers(true)); err != nil {
		return nil, err
	}
	return s, s.prepare(s)
}

// prepare finds what is wrong with a schema and all that are in it, and makes them ready to use.
func (s *schema) prepare(root *schema) error {
	if s == nil {
		return errors.New("null is not a schema")
	}
	for _, t := range s.Type {
		if !slices.Contains([]string{"object", "array", "string", "integer", "number", "boolean"}, t) {
			return fmt.Errorf("the type %q is not known", t)
		}
	}
	if s.Format != "" && s.Format != "date-time" {
		return fmt.Errorf("the format %q is not known", s.Format)
	}
	if s.Ref != "" {
		name, ok := strings.CutPrefix(s.Ref, "#/$defs/")
		if s.target = root.Defs[name]; !ok || s.target == nil {
			return fmt.Errorf("$ref %q leads nowhere", s.Ref)
		}
	}
	if s.Pattern != "" {
		var err error
		if s.pattern, err = regexp.Compile(s.Pattern); err != nil {
			return err
		}
	}
	for _, name := range s.Required {
		if s.Properties[name] == nil && (s.target == nil || s.target.Properties[name] == nil) {
			return fmt.Errorf("%q is required, and is not in properties", name)
		}
	}
	inside := slices.Concat(slices.Collect(maps.Values(s.Defs)), slices.Collect(maps.Values(s.Properties)))
	if s.AdditionalProperties != nil && s.AdditionalProperties.schema != nil {
		inside = append(inside, s.AdditionalProperties.schema)
	}
	for _, one := range []*schema{s.Items, s.PropertyNames} {
		if one != nil {
			inside = append(inside, one)
		}
	}
	for _, one := range inside {
		if err := one.prepare(root); err != nil {
			return err
		}
	}
	return nil
}

func broken(path, rule string, args ...any) error {
	return &Error{Path: path, Rule: fmt.Sprintf(rule, args...)}
}

// check checks a whole document. A version that isn't ours comes first, as it explains anything else.
func (s *schema) check(document any) error {
	if object, ok := document.(map[string]any); ok {
		if v, ok := object["contractVersion"]; ok {
			if err := s.Properties["contractVersion"].checkAt("/contractVersion", v); err != nil {
				return err
			}
		}
	}
	return s.checkAt("", document)
}

// checkAt gives the first rule that v breaks, always the same one for the same document.
func (s *schema) checkAt(path string, v any) error {
	if s.target != nil {
		if err := s.target.checkAt(path, v); err != nil {
			return err
		}
	}
	if len(s.Type) > 0 && !slices.ContainsFunc(s.Type, func(t string) bool { return isType(v, t) }) {
		return broken(path, "type %s", strings.Join(s.Type, ", "))
	}
	if n, ok := v.(float64); s.Const != nil && (!ok || n != float64(*s.Const)) {
		return broken(path, "const %d", *s.Const)
	}
	if text, ok := v.(string); s.Enum != nil && (!ok || !slices.Contains(s.Enum, text)) {
		return broken(path, "enum %s", strings.Join(s.Enum, ", "))
	}
	switch v := v.(type) {
	case string:
		return s.checkString(path, v)
	case float64:
		if s.Minimum != nil && v < *s.Minimum {
			return broken(path, "minimum %v", *s.Minimum)
		}
		if s.Maximum != nil && v > *s.Maximum {
			return broken(path, "maximum %v", *s.Maximum)
		}
	case []any:
		if s.MaxItems != nil && len(v) > *s.MaxItems {
			return broken(path, "maxItems %d", *s.MaxItems)
		}
		for i, item := range v {
			if s.Items == nil {
				break
			}
			if err := s.Items.checkAt(fmt.Sprintf("%s/%d", path, i), item); err != nil {
				return err
			}
		}
	case map[string]any:
		return s.checkObject(path, v)
	}
	return nil
}

func isType(v any, name string) bool {
	switch v := v.(type) {
	case map[string]any:
		return name == "object"
	case []any:
		return name == "array"
	case string:
		return name == "string"
	case bool:
		return name == "boolean"
	case float64:
		return name == "number" || name == "integer" && v == math.Trunc(v)
	}
	return false // null, which no schema here allows
}

func (s *schema) checkString(path, v string) error {
	length := utf8.RuneCountInString(v)
	if s.MinLength != nil && length < *s.MinLength {
		return broken(path, "minLength %d", *s.MinLength)
	}
	if s.MaxLength != nil && length > *s.MaxLength {
		return broken(path, "maxLength %d", *s.MaxLength)
	}
	if s.pattern != nil && !s.pattern.MatchString(v) {
		return broken(path, "pattern %s", s.Pattern)
	}
	if s.Format == "date-time" {
		if _, err := time.Parse(time.RFC3339, v); err != nil {
			return broken(path, "format date-time")
		}
	}
	return nil
}

func (s *schema) checkObject(path string, v map[string]any) error {
	for _, name := range s.Required {
		if _, ok := v[name]; !ok {
			return broken(path, "required %s", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.DependentRequired)) {
		if _, ok := v[name]; !ok {
			continue
		}
		for _, other := range s.DependentRequired[name] {
			if _, ok := v[other]; !ok {
				return broken(path, "%s requires %s", name, other)
			}
		}
	}
	if s.MaxProperties != nil && len(v) > *s.MaxProperties {
		return broken(path, "maxProperties %d", *s.MaxProperties)
	}
	names := slices.Sorted(maps.Keys(v))
	if s.PropertyNames != nil {
		for _, name := range names {
			var err *Error
			if errors.As(s.PropertyNames.checkAt(path, name), &err) {
				return broken(path, "propertyNames %s", err.Rule)
			}
		}
	}
	for _, name := range names {
		property := s.Properties[name]
		if property == nil {
			if s.AdditionalProperties == nil {
				continue
			}
			if property = s.AdditionalProperties.schema; property == nil {
				known := strings.Join(slices.Sorted(maps.Keys(s.Properties)), ", ")
				return broken(path, "additionalProperties false: only %s", known)
			}
		}
		if err := property.checkAt(path+"/"+name, v[name]); err != nil {
			return err
		}
	}
	return nil
}
