// Package words has core's own phrases, and puts them with those of the types for a client. "Languages" in PROTOCOL.md
// describes what a client gets.
package words

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strings"
)

// Phrases are by language tag, and then by name, as in a type's manifest.
type Phrases = map[string]map[string]string

// english is the language that has every phrase.
const english = "en"

//go:embed core.json
var coreJSON []byte

// Core gives core's own phrases.
func Core() (Phrases, error) {
	var core Phrases
	err := json.Unmarshal(coreJSON, &core)
	return core, err
}

// All is every phrase that there is, in every language.
type All struct {
	Core  Phrases            `json:"core"`
	Types map[string]Phrases `json:"types"` // by the type's name
}

// Version changes whenever any of the phrases does, and otherwise stays the same.
func (a All) Version() (string, error) {
	data, err := json.Marshal(a, json.Deterministic(true))
	if err != nil {
		return "", errors.New("write the words as JSON") // the cause could have a phrase in it
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8]), nil // enough to tell a few versions apart
}

// Languages are those that there are any phrases in, sorted.
func (a All) Languages() []string {
	found := map[string]bool{}
	for language := range a.Core {
		found[language] = true
	}
	for _, phrases := range a.Types {
		for language := range phrases {
			found[language] = true
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// In gives every phrase in one language. One that isn't in it comes in the same language without its region, or else in
// English.
func In(phrases Phrases, language string) map[string]string {
	found := map[string]string{}
	for _, tag := range []string{english, withoutRegion(language), language} { // the best is last, as it replaces the others
		for has, some := range phrases {
			if strings.EqualFold(has, tag) {
				maps.Copy(found, some)
			}
		}
	}
	return found
}

// withoutRegion is a language tag up to its region, which has two letters or three digits. What may come after a region
// goes too, as no phrases have it.
func withoutRegion(language string) string {
	parts := strings.Split(language, "-")
	for i, part := range parts[1:] {
		switch {
		case len(part) == 1: // an extension starts, and there is no region in one
			return language
		case len(part) == 2, len(part) == 3 && part[0] <= '9':
			return strings.Join(parts[:i+1], "-")
		}
	}
	return language
}
