// Package contract is what core and a message type agree on: the envelope that a type sends for each
// message, content.json, which holds what the message says, and the manifest, by which a type registers.
//
// The JSON Schemas in schemas are the source of truth. The parsers and Validate check a document against
// them, and then against the few rules that a schema can't say. The Go types say the same as the schemas,
// and a test fails if they differ.
package contract

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strconv"
	"time"
)

// Version is the contractVersion of these types. Within it, only optional fields are added.
const Version = 1

// The most bytes that a document may have as JSON. For content.json, that is before it is gzipped.
const (
	MaxEnvelopeBytes = 1_000_000
	MaxContentBytes  = 1_000_000
)

// Envelope is what a type tells core about one message.
type Envelope struct {
	ContractVersion int            `json:"contractVersion"`
	DedupeKey       string         `json:"dedupeKey"`
	DeliveryID      string         `json:"deliveryId"`
	Direction       Direction      `json:"direction"`
	SortAt          time.Time      `json:"sortAt"` // in UTC
	SenderVerified  Verified       `json:"senderVerified"`
	Title           string         `json:"title,omitempty"`
	Preview         string         `json:"preview,omitempty"`
	Participants    []Participant  `json:"participants,omitempty"`
	DeliveredTo     []string       `json:"deliveredTo,omitempty"`
	Threading       Threading      `json:"threading,omitempty"`
	SenderKind      SenderKind     `json:"senderKind,omitempty"`
	About           *About         `json:"about,omitempty"`
	Variables       map[string]any `json:"variables,omitempty"` // each a string, a boolean or a number
	Hints           Hints          `json:"hints,omitempty"`
	Files           []File         `json:"files,omitempty"`
	Content         ContentRef     `json:"content"`
}

// Direction says whether a message came to the account or was sent from it.
type Direction string

// The directions.
const (
	DirectionIn  Direction = "in"
	DirectionOut Direction = "out"
)

// Verified says whether the type can vouch for the from address.
type Verified string

// The answers.
const (
	VerifiedYes     Verified = "yes"
	VerifiedNo      Verified = "no"
	VerifiedUnknown Verified = "unknown"
)

// Participant is somebody that a message is from or to.
type Participant struct {
	Role    Role     `json:"role"`
	Address Address  `json:"address"`
	Name    string   `json:"name,omitempty"`
	Domains []string `json:"domains,omitempty"` // only on from, nearest first
}

// Role is a participant's part in a message.
type Role string

// The roles.
const (
	RoleFrom Role = "from"
	RoleTo   Role = "to"
	RoleCc   Role = "cc"
	RoleBcc  Role = "bcc"
)

// Address is an address of any kind. Its kind is a name, such as those in a type's manifest.
type Address struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// Threading holds the keys that core finds a message's thread by.
type Threading struct {
	Own   string   `json:"own,omitempty"`
	Joins []string `json:"joins,omitempty"` // the first that leads to a thread wins
	Weak  *Weak    `json:"weak,omitempty"`
}

// Weak is a key that unrelated threads may share, such as one made from a title.
type Weak struct {
	Key               string `json:"key"`
	Search            bool   `json:"search,omitzero"` // look it up, as well as registering it
	WithinDays        int    `json:"withinDays"`
	SharedParticipant bool   `json:"sharedParticipant,omitzero"`
}

// SenderKind is a guess at what sort of sender a message has. None means unknown.
type SenderKind string

// The kinds of sender.
const (
	SenderPerson       SenderKind = "person"
	SenderOrganisation SenderKind = "organisation"
	SenderBulk         SenderKind = "bulk"
	SenderNotification SenderKind = "notification"
	SenderUnknown      SenderKind = "unknown"
)

// About is the thing that a notification is about.
type About struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	State State  `json:"state"`
	Says  string `json:"says,omitempty"` // the sender's own words for the state
	Link  string `json:"link,omitempty"` // https only
}

// State is how the thing that a notification is about stands.
type State string

// The states.
const (
	StateGood    State = "good"
	StateBad     State = "bad"
	StateWaiting State = "waiting"
	StateNone    State = "none"
)

// The two variables that every type has. Both are booleans, and false if left out.
const (
	VariableSuspect   = "suspect"
	VariableAutomatic = "automatic"
)

// Hints say what may be wrong with the stored message.
type Hints struct {
	Lossy     bool   `json:"lossy,omitzero"`
	Truncated bool   `json:"truncated,omitzero"`
	Canary    string `json:"canary,omitempty"`
}

// File is one of a message's files, other than its content.json.
type File struct {
	ID   string   `json:"id"`
	Role FileRole `json:"role"`
	Name string   `json:"name,omitempty"`
}

// FileRole is what a file is to its message.
type FileRole string

// The roles of files.
const (
	FileRaw        FileRole = "raw" // the original
	FileAttachment FileRole = "attachment"
	FileInline     FileRole = "inline" // a picture that the HTML shows
	FileBody       FileRole = "body"   // a part too long for content.json
)

// ContentRef names the file that is content.json.
type ContentRef struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"` // of the file as stored, so gzipped, in lowercase hex
}

// Content is content.json: one version of what a message says.
type Content struct {
	ContractVersion int            `json:"contractVersion"`
	Display         Display        `json:"display"`
	Detail          jsontext.Value `json:"detail,omitzero"`        // an object, which core never interprets
	DetailSchema    string         `json:"detailSchema,omitempty"` // what detail follows, such as sample/1
	Text            Text           `json:"text"`
}

// Display is what any client can show.
type Display struct {
	Text string `json:"text"`
	HTML string `json:"html,omitempty"` // already sanitised
}

// Text is what core searches and summarises, without anything that a person can't see.
type Text struct {
	Subject string `json:"subject,omitempty"`
	Body    string `json:"body"` // without quotes and signatures
	Full    string `json:"full"` // with them
}

// Error is the first rule that a document breaks. It never holds a value from the document, so it can be
// logged.
type Error struct {
	Path string // a JSON Pointer, such as /participants/0/role. Empty for the whole document
	Rule string // such as "maxLength 500"
}

func (e *Error) Error() string {
	if e.Path == "" {
		return "contract: the document breaks the rule: " + e.Rule
	}
	return "contract: " + e.Path + " breaks the rule: " + e.Rule
}

// ParseEnvelope reads an envelope and checks it. If anything is wrong, the error is an *Error.
func ParseEnvelope(data []byte) (Envelope, error) {
	return parse(data, MaxEnvelopeBytes, envelopeSchema, envelopeRules)
}

// ParseContent reads an unzipped content.json and checks it. If anything is wrong, the error is an *Error.
func ParseContent(data []byte) (Content, error) {
	return parse[Content](data, MaxContentBytes, contentSchema, nil)
}

// Validate checks an envelope as ParseEnvelope would once it is written.
func (e Envelope) Validate() error { return validate(e, ParseEnvelope) }

// Validate checks a content.json as ParseContent would once it is written.
func (c Content) Validate() error { return validate(c, ParseContent) }

func validate[T any](v T, parse func([]byte) (T, error)) error {
	data, err := json.Marshal(v)
	if err != nil {
		return jsonError(err)
	}
	_, err = parse(data)
	return err
}

func parse[T any](data []byte, most int, s *schema, rules func(T) error) (T, error) {
	var none, v T
	if len(data) > most {
		return none, broken("", "at most %d bytes", most)
	}
	var tree any
	if err := json.Unmarshal(data, &tree, anySize); err != nil {
		return none, jsonError(err)
	}
	if err := s.check(tree); err != nil {
		return none, err
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return none, jsonError(err)
	}
	if rules != nil {
		if err := rules(v); err != nil {
			return none, err
		}
	}
	return v, nil
}

// anySize reads a number that is too big for a float64 as infinity, where the JSON library would refuse the
// whole document. It may be in detail or in an unknown field, which nobody here reads.
var anySize = json.WithUnmarshalers(json.UnmarshalFromFunc(func(d *jsontext.Decoder, v *any) error {
	if d.PeekKind() != '0' {
		return errors.ErrUnsupported
	}
	number, err := d.ReadValue()
	if err != nil {
		return err
	}
	f, err := strconv.ParseFloat(string(number), 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return err
	}
	*v = f
	return nil
}))

// jsonError gives an Error for one from the JSON library, whose own message may quote the document.
func jsonError(err error) error {
	var semantic *json.SemanticError
	if errors.Is(err, jsontext.ErrDuplicateName) {
		return broken("", "not JSON: a name is there twice")
	}
	if errors.As(err, &semantic) {
		return broken("", "a value has no place in this Go type: a number is too big, or a whole one is written as 1.0")
	}
	return broken("", "not JSON, or not in UTF-8")
}
