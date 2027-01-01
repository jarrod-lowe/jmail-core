package ownrules

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
)

// This file has what a client goes by to see that the starting rules changed, which it calls the default rules. "When starting
// rules change" in RULES.md describes it.

// StartingLists gives every list as a new account has it. Each rule's From has the version that it is now.
func StartingLists() []List {
	lists := make([]List, len(Events))
	for i, event := range Events {
		lists[i] = List{When: event.When, Rules: startingFor(event.When)}
	}
	return lists
}

// StartingVersion changes whenever anything about a starting rule does, or their order, and otherwise stays the same.
func StartingVersion() (string, error) {
	data, err := json.Marshal(rules.Starting, json.Deterministic(true))
	if err != nil {
		return "", errors.New("the starting rules can't be written as JSON")
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8]), nil // enough to tell a few versions apart
}

// sourceMistakes gives what is wrong with the From that somebody sent for a rule.
func sourceMistakes(r Rule) []Mistake {
	for _, s := range starting() {
		switch {
		case s.ID != r.From.ID:
		case s.From.Rev != r.From.Rev:
			return []Mistake{{"/from/rev", notCurrent}}
		default:
			return nil
		}
	}
	return []Mistake{{"/from/id", notThere}}
}

// compared is the rule with its From saying whether its steps are edited. If core no longer has that version, they are, as this
// is only asked about steps that changed since the rule was copied.
func compared(r Rule) (Rule, error) {
	from := *r.From
	from.Edited = true
	for _, s := range starting() {
		if s.ID == from.ID && s.From.Rev == from.Rev {
			same, err := areSame(s.Steps, r.Steps)
			if err != nil {
				return Rule{}, err
			}
			from.Edited = !same
		}
	}
	r.From = &from
	return r, nil
}
