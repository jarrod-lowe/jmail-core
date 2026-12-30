package contract

import (
	"errors"
	"maps"
	"strings"
	"unicode/utf8"

	"github.com/romshark/cldr/locale"
	"github.com/romshark/cldr/plural"
	"github.com/romshark/icumsg"
)

// checkPhrase checks a phrase in ICU MessageFormat. It allows only the parts that every client can fill in alike:
// {name} and {name, plural, …}.
func checkPhrase(path string, language locale.Tag, text string, placeholders []Placeholder) error {
	if !utf8.ValidString(text) {
		return broken(path, "not in UTF-8")
	}
	if err := manifestSchema.Defs["phrase"].checkAt(path, text); err != nil {
		return err
	}
	tokens, err := new(icumsg.Tokenizer).Tokenize(language, nil, text)
	if errors.Is(err, icumsg.ErrUnsupportedPluralRule) {
		return broken(path, "plural options %s, or a number such as =1", pluralOptions(language))
	}
	if err != nil {
		return broken(path, "ICU MessageFormat: %v", err) // the library's errors never quote the text
	}
	blank := strings.TrimSpace(text) == ""
	found := map[string]bool{} // each placeholder, and whether it is a plural
	for i, token := range tokens {
		switch token.Type {
		case icumsg.TokenTypeArgName: // it comes just after the start of its argument
			name := token.String(text, tokens)
			found[name] = found[name] || tokens[i-1].Type == icumsg.TokenTypePlural
		case icumsg.TokenTypeOptionTerm:
			_, inside, _ := strings.Cut(token.String(text, tokens), "{")
			blank = blank || strings.TrimSpace(strings.TrimSuffix(inside, "}")) == ""
		case icumsg.TokenTypeLiteral, icumsg.TokenTypeSimpleArg, icumsg.TokenTypePlural, icumsg.TokenTypeComplexArgTerm,
			icumsg.TokenTypeOptionName, icumsg.TokenTypeOptionNumber, icumsg.TokenTypeOptionZero, icumsg.TokenTypeOptionOne,
			icumsg.TokenTypeOptionTwo, icumsg.TokenTypeOptionFew, icumsg.TokenTypeOptionMany, icumsg.TokenTypeOptionOther:
		default:
			return broken(path, "only {name} and {name, plural, …}, no other ICU arguments")
		}
	}
	if blank {
		return broken(path, "text that is not blank, also in each option of a plural")
	}
	want := map[string]bool{}
	list := []string{}
	for _, p := range placeholders {
		want[p.Name] = p.Plural
		if p.Plural {
			list = append(list, "{"+p.Name+", plural}")
		} else {
			list = append(list, "{"+p.Name+"}")
		}
	}
	if len(list) == 0 {
		list = []string{"none"}
	}
	if !maps.Equal(found, want) {
		return broken(path, "placeholders %s", strings.Join(list, ", "))
	}
	return nil
}

// pluralOptions lists the plural categories of a language. One that the library has no rules for, such as Māori, has
// only other: then every client picks the same words, whatever rules it has.
func pluralOptions(language locale.Tag) string {
	has, _ := plural.LocaleCategories(language)
	names := []string{}
	for _, category := range []struct {
		name string
		used bool
	}{
		{plural.Zero, has.Zero}, {plural.One, has.One}, {plural.Two, has.Two},
		{plural.Few, has.Few}, {plural.Many, has.Many}, {plural.Other, has.Other},
	} {
		if category.used {
			names = append(names, category.name)
		}
	}
	return strings.Join(names, ", ")
}
