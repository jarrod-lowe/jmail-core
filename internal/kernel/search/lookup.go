package search

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var joinedDigits = regexp.MustCompile(`\p{Nd}[-/.]\p{Nd}`)

// isLookup says whether somebody is looking for one exact thing: a code, an address, or a phrase in quotes. This is is_lookup
// in spikes/search/searchspike/rescore.py, and testdata/lookups.json has what that says. Go's expressions have no lookahead,
// so this looks at each word by hand.
func isLookup(text string) bool {
	if strings.ContainsAny(text, "@\"“") || joinedDigits.MatchString(text) {
		return true
	}
	for word := range strings.FieldsFuncSeq(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '_' }) {
		digits, letters := 0, 0
		for _, r := range word {
			switch {
			case unicode.IsDigit(r):
				digits++
			case r != '_':
				letters++
			}
		}
		if digits > 0 && letters > 0 || digits >= 5 && digits == utf8.RuneCountInString(word) { // a year alone isn't one
			return true
		}
	}
	return false
}
