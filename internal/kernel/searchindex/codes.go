package searchindex

import (
	"iter"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This is extract_codes from spikes/search/searchspike/codes.py, and "Codes" in SEARCH-DESIGN.md describes it. Go's
// expressions have no lookahead, and their \w and \b know only ASCII, so groupedCodes does that part by hand.
var (
	address = regexp.MustCompile(`[\p{L}\p{N}_.+-]+@[\p{L}\p{N}_-]+(?:\.[\p{L}\p{N}_-]+)+`)
	amount  = regexp.MustCompile(`[$€£¥][\s\v\x1c-\x1f\x{85}\p{Z}]?(\p{Nd}{1,3}(?:,\p{Nd}{3})+|\p{Nd}+)(?:\.(\p{Nd}{2}))?`)
	grouped = regexp.MustCompile(`^[A-Za-z0-9]+(?:[-/.][A-Za-z0-9]+)*`)
	small   = regexp.MustCompile(`^[0-9]{1,3}(?:\.[0-9]+)?$`)
	pieces  = regexp.MustCompile(`[a-z]+|[0-9]+`)
	joined  = regexp.MustCompile(`[\p{L}\p{M}\p{N}]+(?:[.'’][\p{L}\p{M}\p{N}]+)+`)
)

const joiners = "-/."

// wordList has each word once, in the order that they came in, with spaces between them. It takes no more than a vector can have,
// as a long message can have so many that the function would have no memory left.
type wordList struct {
	text strings.Builder
	had  map[string]bool
}

// add says whether there is room for more.
func (l *wordList) add(words ...string) bool {
	if l.had == nil {
		l.had = map[string]bool{}
	}
	for _, word := range words {
		if l.text.Len() > maxMetadata {
			return false
		}
		if word == "" || l.had[word] {
			continue
		}
		l.had[word] = true
		if l.text.Len() > 0 {
			l.text.WriteByte(' ')
		}
		l.text.WriteString(word)
	}
	return true
}

// matches gives the groups of each match, one match at a time. The expression must not look at what is before a match.
func matches(of *regexp.Regexp, text string) iter.Seq[[]string] {
	return func(yield func([]string) bool) {
		for {
			at := of.FindStringSubmatchIndex(text)
			if at == nil {
				return
			}
			groups := make([]string, len(at)/2)
			for i := range groups {
				if at[2*i] >= 0 {
					groups[i] = text[at[2*i]:at[2*i+1]]
				}
			}
			if !yield(groups) {
				return
			}
			text = text[at[1]:]
		}
	}
}

// codesIn gives the codes, addresses and numbers in a text, in the forms that somebody may search for, each once.
func codesIn(text string) string {
	var found wordList
	for match := range matches(address, text) {
		whole := strings.Trim(strings.ToLower(match[0]), ".")
		local, domain, _ := strings.Cut(whole, "@")
		name, _, _ := strings.Cut(local, "+")
		label, _, _ := strings.Cut(domain, ".")
		if !found.add(whole, local, name, domain, label) {
			return found.text.String()
		}
	}
	rest := address.ReplaceAllLiteralString(text, " ")
	for match := range matches(amount, rest) {
		whole := strings.ReplaceAll(match[1], ",", "")
		cents := ""
		if match[2] != "" {
			cents = whole + "." + match[2]
		}
		if !found.add(whole, cents) {
			return found.text.String()
		}
	}
	for code := range groupedCodes(rest) {
		if !found.add(formsOf(strings.ToLower(code))...) {
			break
		}
	}
	return found.text.String()
}

// groupedCodes finds letters and digits, with joiners between them, that start and end where a word does, and have a digit
// in them or in what is joined to them.
func groupedCodes(text string) iter.Seq[string] {
	return func(yield func(string) bool) {
		before := ' '
		runEnd, lastDigit := 0, -1 // of the run of word characters and joiners that at is in
		for at := 0; at < len(text); {
			if at >= runEnd {
				runEnd, lastDigit = run(text, at)
			}
			r, size := utf8.DecodeRuneInString(text[at:])
			code := ""
			if alphanumeric(r) && !inWord(before) && lastDigit >= at {
				code = codeAt(text[at:runEnd])
			}
			if code == "" {
				before = r
				at += size
				continue
			}
			if !yield(code) {
				return
			}
			at += len(code)
			before = rune(code[len(code)-1])
		}
	}
}

// codeAt is the code that a run starts with, or nothing.
func codeAt(run string) string {
	code := grouped.FindString(run)
	if next, _ := utf8.DecodeRuneInString(run[len(code):]); inWord(next) {
		// Its last group goes on, with an accent or a _, so the code ends before that.
		return code[:max(0, strings.LastIndexAny(code, joiners))]
	}
	return code
}

// run is where the run of word characters and joiners that starts here ends, and where its last digit is, or -1. If none
// starts here, the end is that of the next character.
func run(text string, start int) (end, lastDigit int) {
	lastDigit = -1
	for i, r := range text[start:] {
		if !inWord(r) && !strings.ContainsRune(joiners, r) {
			return max(start+i, start+1), lastDigit
		}
		if unicode.IsDigit(r) {
			lastDigit = start + i
		}
	}
	return len(text), lastDigit
}

func alphanumeric(r rune) bool {
	return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9'
}

func inWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }

// formsOf gives nothing for a number that is just a number.
func formsOf(code string) []string {
	groups := strings.FieldsFunc(code, func(r rune) bool { return strings.ContainsRune(joiners, r) })
	if !strings.ContainsFunc(code, unicode.IsLetter) && (len(groups) == 1 && len(code) < 5 || small.MatchString(code)) {
		return nil
	}
	forms := []string{code, strings.Join(groups, "")}
	if len(groups) > 1 {
		forms = append(forms, strings.Join(groups[:len(groups)-1], ""))
		forms = append(forms, groups...)
	}
	for _, group := range groups {
		if parts := pieces.FindAllString(group, -1); len(parts) > 1 {
			forms = append(forms, parts...)
		}
	}
	return forms
}

// joinedIn gives the parts of the words that a dot or an apostrophe joins, each once. AWS takes such a pair for one word, so
// "budget" wouldn't find budget.xlsx without them.
func joinedIn(text string) string {
	var found wordList
	for match := range matches(joined, text) {
		if !found.add(strings.FieldsFunc(strings.ToLower(match[0]), func(r rune) bool { return strings.ContainsRune(".'’", r) })...) {
			break
		}
	}
	return found.text.String()
}
