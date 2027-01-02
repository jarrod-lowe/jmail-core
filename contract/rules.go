package contract

import (
	"fmt"
	"maps"
	"slices"
	"strings"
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
	ofVariables, err := variableRules(m.Variables)
	if err != nil {
		return err
	}
	for _, name := range ofVariables {
		if _, ok := m.Words["en"][name]; !ok {
			return broken("/words/en/"+name, "required, as the type has variables")
		}
	}
	ofForm, optional, err := formRules(m)
	if err != nil {
		return err
	}
	for _, name := range ofForm {
		if _, ok := m.Words["en"][name]; !ok {
			return broken("/words/en/"+name, "required, as the type has a form")
		}
	}
	placeholders, known := Phrases(), slices.Concat([]string{PhraseName, PhraseCount}, ofVariables, ofForm, optional)
	for _, language := range slices.Sorted(maps.Keys(m.Words)) {
		path := "/words/" + language
		tag, err := checkLanguage(path, language)
		if err != nil {
			return err
		}
		phrases := m.Words[language]
		for _, name := range slices.Sorted(maps.Keys(phrases)) {
			if !slices.Contains(known, name) {
				return broken(path, "only name, count, and the phrases of the variables and the form that the type has")
			}
			if err := checkPhrase(path+"/"+name, tag, phrases[name], placeholders[name]); err != nil {
				return err
			}
			// Core gives rule editors these as they are, and not as ICU MessageFormat.
			isAsIs := slices.Contains(ofVariables, name) || name == PhraseName && len(ofVariables) > 0
			if isAsIs && (strings.ContainsAny(phrases[name], "{}") || strings.Contains(phrases[name], "''")) {
				return broken(path+"/"+name, "no {, } or double apostrophe")
			}
		}
	}
	return nil
}

// variableRules checks a type's variables, and gives the names of the phrases that they need.
func variableRules(variables []Variable) (phrases []string, err error) {
	if len(variables) == 0 {
		return nil, nil
	}
	phrases = []string{PhraseAbout}
	had := map[string]bool{VariableSuspect: true, VariableAutomatic: true}
	for i, v := range variables {
		path := fmt.Sprintf("/variables/%d", i)
		if had[v.Key] {
			return nil, broken(path+"/key", "another key than suspect, automatic and those of the other variables")
		}
		had[v.Key] = true
		if (v.Kind == KindChoice) != (len(v.Values) > 0) {
			return nil, broken(path, "values for a choice, and for nothing else")
		}
		phrases = append(phrases, PhraseVariable(v.Key), PhraseAboutVariable(v.Key))
		for j, value := range v.Values {
			if slices.Contains(v.Values[:j], value) {
				return nil, broken(fmt.Sprintf("%s/values/%d", path, j), "another value than those before it")
			}
			phrases = append(phrases, PhraseValue(v.Key, value))
		}
	}
	return phrases, nil
}
