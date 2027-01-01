// Package names tidies and compares the names that people give to things, such as labels and contacts.
package names

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Clean gives a name as it is stored: in NFC, with no space around it, and one space for each run of white space in it. ok is
// false if nothing is left of it, if it has more characters than longest, or if it isn't plain text.
func Clean(given string, longest int) (name string, ok bool) {
	tidy := strings.Join(strings.Fields(norm.NFC.String(given)), " ")
	if tidy == "" || !utf8.ValidString(tidy) || utf8.RuneCountInString(tidy) > longest || strings.ContainsFunc(tidy, unicode.IsControl) {
		return "", false
	}
	return tidy, true
}

// Folded is the same for two names that differ only in capital letters, or in how Unicode writes the same character. It is
// Unicode's canonical caseless match (D145 in chapter 3 of its standard).
func Folded(name string) string {
	return norm.NFD.String(cases.Fold().String(norm.NFD.String(name)))
}
