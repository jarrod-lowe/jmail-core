package madeuptype

import "github.com/jarrod-lowe/jmail-core/contract"

// WithVariables is the manifest of a made-up type with a variable of each kind, for tests. Its scan is as email's.
func WithVariables(name string) contract.Manifest {
	m := Manifest(name)
	m.Variables = []contract.Variable{
		{Key: "scan", Kind: contract.KindChoice, Values: []string{"clean", "spam", "virus", "unsure", "unchecked"}},
		{Key: "list", Kind: contract.KindText}, {Key: "size", Kind: contract.KindNumber}, {Key: "isUrgent", Kind: contract.KindYesNo},
	}
	words := m.Words["en"]
	words[contract.PhraseAbout] = "What was found out about a made-up message."
	for _, v := range m.Variables {
		words[contract.PhraseVariable(v.Key)], words[contract.PhraseAboutVariable(v.Key)] = "the "+v.Key, "The sentence on "+v.Key+"."
		for _, value := range v.Values {
			words[contract.PhraseValue(v.Key, value)] = "it is " + value
		}
	}
	return m
}
