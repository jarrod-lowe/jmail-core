package rows

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// Record is what the relay reads of one record of a table's stream:
// https://docs.aws.amazon.com/amazondynamodb/latest/APIReference/API_streams_Record.html
type Record struct {
	EventID  string `json:"eventID"`
	Name     string `json:"eventName"`
	Identity struct {
		Type      string `json:"type"`
		Principal string `json:"principalId"`
	} `json:"userIdentity"`
	Change struct {
		At       json.Number      `json:"ApproximateCreationDateTime"` // seconds since 1970
		New      map[string]Value `json:"NewImage"`
		Old      map[string]Value `json:"OldImage"`
		Sequence string           `json:"SequenceNumber"`
	} `json:"dynamodb"`
	ARN string `json:"eventSourceARN"`
}

// unreadable is an error that says nothing of what is in the row.
type unreadable string

func (u unreadable) Error() string { return string(u) }

// Read reads one record. Its errors say nothing of what is in the row.
func Read(raw []byte) (Record, error) {
	var r Record
	if err := json.Unmarshal(raw, &r); err != nil {
		var known unreadable
		if errors.As(err, &known) {
			return Record{}, known
		}
		return Record{}, unreadable("the record is not in the form that a stream has")
	}
	if _, err := r.What(); err != nil {
		return Record{}, err
	}
	if _, err := r.Time(); err != nil || r.EventID == "" {
		return Record{}, unreadable("the record has no id or no time")
	}
	return r, nil
}

// Time is when the row changed, as RFC 3339 in UTC.
func (r Record) Time() (string, error) {
	at, err := r.Change.At.Float64()
	if err != nil || at <= 0 {
		return "", unreadable("the record has no time")
	}
	return time.UnixMilli(int64(math.Round(at * 1000))).UTC().Format(time.RFC3339Nano), nil
}

// What says that DynamoDB itself took a row away, as it had expired:
// https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/time-to-live-ttl-streams.html
const (
	serviceIdentity = "Service"
	dynamoDB        = "dynamodb.amazonaws.com"
)

// What is what happened to the row.
func (r Record) What() (string, error) {
	switch {
	case r.Change.New != nil && r.Change.Old != nil:
		return Changed, nil
	case r.Change.New != nil:
		return Added, nil
	case r.Change.Old != nil && r.Identity.Type == serviceIdentity && r.Identity.Principal == dynamoDB:
		return Expired, nil
	case r.Change.Old != nil:
		return Removed, nil
	}
	return "", unreadable("the record has neither copy of the row")
}

// Wants reports whether this change of a row gives the event. what is the record's What.
func (e Event) Wants(what string, r Record) bool {
	return slices.Contains(e.On, what) && e.Filter.pass(r) && e.Refine.pass(r)
}

func (t *Tests) pass(r Record) bool {
	if t == nil {
		return true
	}
	if len(t.Changed) > 0 && !slices.ContainsFunc(t.Changed, func(path []string) bool {
		return !same(at(r.Change.New, path), at(r.Change.Old, path))
	}) {
		return false
	}
	return passAll(t.New, r.Change.New) && passAll(t.Old, r.Change.Old)
}

// passAll reports whether every field that is asked about passes.
func passAll(fields map[string]Field, row map[string]Value) bool {
	for name, f := range fields {
		var v *Value
		if there, ok := row[name]; ok {
			v = &there
		}
		if !f.pass(v) {
			return false
		}
	}
	return true
}

// pass takes nil for a field that the row does not have.
func (f Field) pass(v *Value) bool {
	if f.Fields != nil {
		if v == nil {
			v = &Value{}
		}
		return passAll(f.Fields, v.Map) // a value that is not a map has no fields
	}
	return slices.ContainsFunc(f.Any, func(t Test) bool { return t.pass(v) })
}

var simple = []string{Text, Number, Bool}

func (t Test) pass(v *Value) bool {
	if t.Exists != nil && *t.Exists != (v != nil) {
		return false
	}
	if t.ExistsSimple != nil && *t.ExistsSimple != (v != nil && slices.Contains(simple, v.Type)) {
		return false
	}
	if v == nil {
		return t.Exists != nil || t.ExistsSimple != nil // nothing else can be true of what is not there
	}
	equal := func(want Value) bool { return same(v, &want) }
	text := func(want *string, is func(s, want string) bool) bool {
		return want == nil || v.Type == Text && is(v.Text, *want)
	}
	number := func(limit *string, is func(order int) bool) bool {
		return limit == nil || v.Type == Number && is(compare(v.Text, *limit))
	}
	return (t.Equals == nil || equal(*t.Equals)) &&
		(len(t.Not) == 0 || v.Type == t.Not[0].Type && !slices.ContainsFunc(t.Not, equal)) &&
		text(t.StartsWith, strings.HasPrefix) &&
		text(t.EndsWith, strings.HasSuffix) &&
		text(t.ContainsText, strings.Contains) &&
		text(t.Matches, matches) &&
		(t.HasItem == nil || v.holds(*t.HasItem)) &&
		number(t.Above, func(o int) bool { return o > 0 }) &&
		number(t.AtLeast, func(o int) bool { return o >= 0 }) &&
		number(t.Below, func(o int) bool { return o < 0 }) &&
		number(t.AtMost, func(o int) bool { return o <= 0 })
}

// holds reports whether a list or a set has the item.
func (v *Value) holds(item Value) bool {
	return slices.ContainsFunc(v.Items, func(i Value) bool { return same(&i, &item) })
}

// matches reports whether s is what the pattern says, where each * stands for any text, or none.
func matches(s, pattern string) bool {
	parts := strings.Split(pattern, "*")
	first, last := parts[0], parts[len(parts)-1]
	if len(parts) == 1 {
		return s == pattern
	}
	if !strings.HasPrefix(s, first) {
		return false
	}
	s = s[len(first):]
	for _, part := range parts[1 : len(parts)-1] {
		_, rest, ok := strings.Cut(s, part)
		if !ok {
			return false
		}
		s = rest
	}
	return strings.HasSuffix(s, last)
}

// Write is the event as it goes to the bus, and the paths of what the row did not have. The same
// change always gives the same bytes.
func (e Event) Write(r Record) (event []byte, missing []string) {
	var out strings.Builder
	if !e.Shape.write(&out, r, &missing) {
		return []byte("{}"), missing // unreachable: an event is an object, which is always there
	}
	return []byte(out.String()), missing
}

// write reports whether there was anything to write.
func (s Shape) write(out *strings.Builder, r Record, missing *[]string) bool {
	switch {
	case s.Fixed != nil:
		s.Fixed.write(out)
	case s.From != nil:
		row := r.Change.New
		if s.From[0] == Old {
			row = r.Change.Old
		}
		v := at(row, s.From[1:])
		if v == nil {
			*missing = append(*missing, strings.Join(s.From, "."))
			return false
		}
		v.write(out)
	case s.Items != nil:
		out.WriteByte('[')
		first := true
		for _, item := range s.Items {
			writeNext(out, &first, "", item, r, missing)
		}
		out.WriteByte(']')
	default:
		out.WriteByte('{')
		first := true
		for _, name := range slices.Sorted(maps.Keys(s.Fields)) {
			var key strings.Builder
			writeText(&key, name)
			writeNext(out, &first, key.String()+":", s.Fields[name], r, missing)
		}
		out.WriteByte('}')
	}
	return true
}

// writeNext writes one more part of a list or an object, and nothing if the row does not have it.
func writeNext(out *strings.Builder, first *bool, key string, s Shape, r Record, missing *[]string) {
	var part strings.Builder
	if !s.write(&part, r, missing) {
		return
	}
	if !*first {
		out.WriteByte(',')
	}
	*first = false
	out.WriteString(key)
	out.WriteString(part.String())
}
