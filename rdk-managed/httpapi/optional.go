package httpapi

import "encoding/json"

// Optional is a field that can be left out and can also be null, which are different
// things: in a change, the first often means to keep a value, and the second to clear it.
type Optional[T any] struct {
	Present bool
	Value   *T // nil if the field is null, or not there
}

// Some is a field with a value.
func Some[T any](value T) Optional[T] { return Optional[T]{Present: true, Value: &value} }

// Null is a field that is there, and null.
func Null[T any]() Optional[T] { return Optional[T]{Present: true} }

// IsZero makes encoding/json leave the field out, with omitzero.
func (o Optional[T]) IsZero() bool { return !o.Present }

// MarshalJSON writes the value, or null.
func (o Optional[T]) MarshalJSON() ([]byte, error) { return json.Marshal(o.Value) }

// UnmarshalJSON reads the value, or null. It is not called for a field that is not there.
func (o *Optional[T]) UnmarshalJSON(b []byte) error {
	o.Present, o.Value = true, nil
	return json.Unmarshal(b, &o.Value)
}
