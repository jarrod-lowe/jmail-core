package rows

// What happened to a row.
const (
	Added   = "added"
	Changed = "changed"
	Removed = "removed"
	Expired = "expired"
)

// The copies of a row.
const (
	New = "new"
	Old = "old"
)

// Settings is what one table's relay does. rdk apply writes it as settings.json.
type Settings struct {
	// Key is the table's partition key, which every row has.
	Key    string  `json:"partition_key"`
	Events []Event `json:"events"`
}

// Event is one entry of a table's connection to a bus.
type Event struct {
	Name string   `json:"event"`
	Bus  string   `json:"bus"`
	On   []string `json:"on"`
	// A row must pass both.
	Filter *Tests `json:"filter,omitempty"`
	Refine *Tests `json:"refine,omitempty"`
	Shape  Shape  `json:"reshape"`
}

// Tests is a filter or a refine. All of it must pass.
type Tests struct {
	New map[string]Field `json:"new,omitempty"`
	Old map[string]Field `json:"old,omitempty"`
	// Changed has paths of fields. One that is not the same in both copies is enough.
	Changed [][]string `json:"changed,omitempty"`
}

// Field is what is asked of one field: either tests of the fields in it, which must all pass, or a
// list of tests of the field itself, where one is enough.
type Field struct {
	Fields map[string]Field `json:"fields,omitempty"`
	Any    []Test           `json:"any,omitempty"`
}

// Test is one item of a field's list. All that it has must hold.
type Test struct {
	Equals     *Value  `json:"equals,omitempty"`
	Not        []Value `json:"not,omitempty"` // all of one type
	StartsWith *string `json:"starts_with,omitempty"`
	EndsWith   *string `json:"ends_with,omitempty"`
	HasItem    *Value  `json:"has_item,omitempty"`
	Exists     *bool   `json:"exists,omitempty"`
	// ExistsSimple is exists in a filter, for which AWS sees only a text, a number, and true or
	// false. Any other value is as if it were not there.
	ExistsSimple *bool   `json:"exists_simple,omitempty"`
	Above        *string `json:"above,omitempty"` // a number, as text, for its digits
	AtLeast      *string `json:"at_least,omitempty"`
	Below        *string `json:"below,omitempty"`
	AtMost       *string `json:"at_most,omitempty"`
	ContainsText *string `json:"contains_text,omitempty"`
	Matches      *string `json:"matches,omitempty"`
}

// Shape is what an event has in it, or a part of that: one of these four.
type Shape struct {
	Fields map[string]Shape `json:"fields,omitempty"`
	Items  []Shape          `json:"items,omitempty"`
	Fixed  *Value           `json:"fixed,omitempty"`
	// From is a copy of the row, and the path of a field in it.
	From []string `json:"from,omitempty"`
}
