package contract

import (
	"fmt"
	"maps"
	"slices"
)

// maxOwnVariables is how many variables a message may have, besides suspect and automatic.
const maxOwnVariables = 20

// envelopeRules has the rules that the schema can't say.
func envelopeRules(e Envelope) error {
	for i, p := range e.Participants {
		if len(p.Domains) > 0 && p.Role != RoleFrom {
			return broken(fmt.Sprintf("/participants/%d/domains", i), "only on from")
		}
	}
	own := 0
	for name := range e.Variables {
		if name != VariableSuspect && name != VariableAutomatic {
			own++
		}
	}
	if own > maxOwnVariables {
		return broken("/variables", "at most %d besides suspect and automatic", maxOwnVariables)
	}
	ids := map[string]bool{}
	for i, f := range e.Files {
		if ids[f.ID] {
			return broken(fmt.Sprintf("/files/%d/id", i), "another file has this id")
		}
		ids[f.ID] = true
	}
	if ids[e.Content.File] {
		return broken("/content/file", "files has this id too")
	}
	return nil
}

// manifestRules has the rules that the schema can't say.
func manifestRules(m Manifest) error {
	placeholders := Phrases()
	for _, language := range slices.Sorted(maps.Keys(m.Words)) {
		path := "/words/" + language
		tag, err := checkLanguage(path, language)
		if err != nil {
			return err
		}
		phrases := m.Words[language]
		for _, name := range slices.Sorted(maps.Keys(phrases)) {
			if err := checkPhrase(path+"/"+name, tag, phrases[name], placeholders[name]); err != nil {
				return err
			}
		}
	}
	return nil
}
