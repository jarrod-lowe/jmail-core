package contract

import (
	"slices"

	"github.com/romshark/cldr/locale"
)

// MaxManifestBytes is the most bytes that a manifest may have as JSON.
const MaxManifestBytes = 256_000

// Manifest is what a type tells core about itself, when it registers. Unlike in the other documents, an unknown
// field is refused.
type Manifest struct {
	Type            string                       `json:"type"`
	ContractVersion int                          `json:"contractVersion"`
	Icon            Icon                         `json:"icon"`
	Tone            Tone                         `json:"tone"`
	Audience        Audience                     `json:"audience"`
	AddressKinds    []string                     `json:"addressKinds,omitempty"`
	DetailSchema    string                       `json:"detailSchema,omitempty"` // what Content.Detail follows
	Summarise       bool                         `json:"summarise"`
	Words           map[string]map[string]string `json:"words"` // by language tag, and then by the names in Phrases
}

// Icon is the name of a picture. Each client draws its own.
type Icon string

// The icons.
const (
	IconEnvelope Icon = "envelope"
	IconMessage  Icon = "message"
)

// Tone is what a message of the type means to a person, for a client to show as it likes.
type Tone string

// The tones.
const (
	TonePlain   Tone = "plain"
	TonePrivate Tone = "private"
)

// Audience is who can ever see a message of the type.
type Audience string

// The audiences.
const (
	AudienceParticipants Audience = "participants"
	AudienceAccount      Audience = "account" // only those with access to the account
)

// The names of a type's phrases.
const (
	PhraseName  = "name"
	PhraseCount = "count"
)

// Placeholder is what a client fills in in a phrase. A plural is a number, which also picks the words, as in
// {count, plural, one {# email} other {# emails}}. Any other is text, as in {name}.
type Placeholder struct {
	Name   string
	Plural bool
}

// Phrases gives a type's phrases, and the placeholders that each has in every language.
func Phrases() map[string][]Placeholder {
	return map[string][]Placeholder{
		PhraseName:  nil,
		PhraseCount: {{Name: "count", Plural: true}},
	}
}

// ParseManifest reads a manifest and checks it. If anything is wrong, the error is an *Error. It can't tell that
// audience has changed, as only core knows what it was.
func ParseManifest(data []byte) (Manifest, error) {
	return parse(data, MaxManifestBytes, manifestSchema, manifestRules)
}

// Validate checks a manifest as ParseManifest would once it is written.
func (m Manifest) Validate() error { return validate(m, ParseManifest) }

// CheckPhrase checks one phrase as ParseManifest does, for phrases that are not in a manifest, such as core's own.
// It must have exactly these placeholders. If anything is wrong, the error is an *Error with no path.
func CheckPhrase(language, text string, placeholders []Placeholder) error {
	tag, err := checkLanguage("", language)
	if err != nil {
		return err
	}
	return checkPhrase("", tag, text, placeholders)
}

// checkLanguage reads a language tag. One language must have one spelling, or a manifest could have it twice.
func checkLanguage(path, language string) (locale.Tag, error) {
	tag, err := locale.Parse(language)
	short := manifestSchema.Properties["words"].PropertyNames.checkAt("", language) == nil // no variants or extensions
	noLanguage := slices.Contains([]string{"und", "mul", "mis", "zxx"}, tag.Language())
	if err != nil || !short || noLanguage || tag.String() != language || tag.Validate() != nil {
		return locale.Tag{}, broken(path, "a known language, in the canonical form of its tag (BCP 47)")
	}
	return tag, nil
}
