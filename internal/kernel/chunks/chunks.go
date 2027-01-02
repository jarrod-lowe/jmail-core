// Package chunks splits what a message says into the texts that its vectors are made from, for search. "Vectors:
// several to a message" in SEARCH-DESIGN.md describes them. A search needs to know how many vectors each message has, so
// whatever counts them and whatever stores them must both use Of.
package chunks

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/clipperhouse/uax29/v2/sentences"

	"github.com/jarrod-lowe/jmail-core/contract"
)

// A change to any of these, or to anything else that changes what Of gives, needs a new index for every account, and
// its vectors counted again.
const (
	maxLength     = 4000 // the most characters of the message's own words, less the blank lines between paragraphs
	overlap       = 2    // how many paragraphs a chunk repeats from the one before
	maxSubject    = 1000 // characters: a subject has no limit of its own, and is in every chunk
	maxRecipients = 10   // or a long list of them would drown the message's own words
)

// subjectKey is the key of the chunk that has only the subject.
const subjectKey = "subject"

// Chunk is the text of one of a message's vectors.
type Chunk struct {
	Key  string // which one it is of its message: "0", "1" and on, or "subject"
	Text string
}

// Of gives a message's chunks, always the same ones for the same message. There is always a "0", even if the message
// says nothing.
func Of(envelope contract.Envelope, content contract.Content) []Chunk {
	subject := strings.TrimSpace(first(maxSubject, content.Text.Subject))
	top := header(subject, envelope.Participants)
	var all []Chunk
	for i, text := range pack(paragraphs(withoutNoise(content.Text.Body))) {
		all = append(all, Chunk{Key: strconv.Itoa(i), Text: top + text})
	}
	if subject != "" {
		all = append(all, Chunk{Key: subjectKey, Text: subject})
	}
	return all
}

// Others gives the keys that other versions of a message can have, and these chunks of it don't. None of those versions had more
// chunks than this.
func Others(of []Chunk, most int64) []string {
	var keys []string
	for i := range most {
		keys = append(keys, strconv.FormatInt(i, 10))
	}
	return slices.DeleteFunc(append(keys, subjectKey), func(key string) bool {
		return slices.ContainsFunc(of, func(c Chunk) bool { return c.Key == key })
	})
}

// first is the start of a text, up to so many characters.
func first(most int, text string) string {
	count := 0
	for i := range text {
		if count == most {
			return text[:i]
		}
		count++
	}
	return text
}

// header goes before the words of every chunk. If a message is from several, it names the first.
func header(subject string, participants []contract.Participant) string {
	var from string
	var to []string
	for _, p := range participants {
		switch {
		case p.Role != contract.RoleFrom:
			to = append(to, p.Address.Value)
		case from == "" && p.Name != "":
			from = fmt.Sprintf("%s <%s>", p.Name, p.Address.Value)
		case from == "":
			from = p.Address.Value
		}
	}
	var lines strings.Builder
	for _, line := range []struct{ name, value string }{
		{"Subject", subject}, {"From", from}, {"To", strings.Join(to[:min(len(to), maxRecipients)], ", ")},
	} {
		if line.value != "" {
			lines.WriteString(line.name + ": " + line.value + "\n")
		}
	}
	if lines.Len() > 0 {
		lines.WriteString("\n")
	}
	return lines.String()
}

// noise is a link, whose site is worth keeping, or else a UUID, a long hex number or a version.
var noise = regexp.MustCompile(`https?://([^ \t\r\n?#/]*)[^ \t\r\n]*` +
	`|\b(?:[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}|[0-9a-fA-F]{16,}\b|[vV][0-9]+(?:\.[0-9]+)*\b)[ \t]*`)

// withoutNoise leaves out what says nothing about a message's meaning. Search still finds those by their letters, as it
// has the whole text for that.
func withoutNoise(text string) string {
	return noise.ReplaceAllString(text, "$1")
}

// paragraphs are what blank lines and dividers separate, with those that are too long cut into pieces.
func paragraphs(text string) []string {
	var found, lines []string
	end := func() {
		if paragraph := strings.TrimSpace(strings.Join(lines, "\n")); paragraph != "" {
			found = append(found, cut(paragraph)...)
		}
		lines = lines[:0]
	}
	for line := range strings.SplitSeq(text, "\n") {
		switch strings.TrimSpace(line) {
		case "", "---", "***":
			end()
		default:
			lines = append(lines, line)
		}
	}
	end()
	return found
}

// cut gives pieces that are no longer than a chunk may be.
func cut(paragraph string) []string {
	var pieces []string
	rest := []rune(paragraph)
	for len(rest) > maxLength {
		at := cutAt(rest[:maxLength])
		pieces = append(pieces, strings.TrimSpace(string(rest[:at])))
		rest = rest[at:]
	}
	pieces = append(pieces, strings.TrimSpace(string(rest)))
	return slices.DeleteFunc(pieces, func(piece string) bool { return piece == "" })
}

// cutAt is where to end a piece: after the last sentence, or else word, that ends in the last quarter of the text, or
// else at its end. It gives the library no more than that quarter, as a sentence that ends in many brackets or spaces
// takes it a time that grows with their square, and anybody can send one.
func cutAt(text []rune) int {
	start := len(text) - len(text)/4
	last := string(text[start:])
	at := -1
	for found := sentences.FromString(last); found.Next(); {
		if found.End() < len(last) { // the last may go on after the text
			at = found.End()
		}
	}
	if at < 0 {
		at = strings.LastIndexFunc(last, unicode.IsSpace)
	}
	if at < 0 {
		return len(text)
	}
	return start + utf8.RuneCountInString(last[:at])
}

// pack puts as many paragraphs in each text as fit. Each text after the first starts with the last paragraphs of the
// one before, unless that had no others, and as far as the next paragraph still fits after them. It always gives one.
func pack(paragraphs []string) []string {
	var packed []string
	start, length := 0, 0
	for i, paragraph := range paragraphs {
		more := utf8.RuneCountInString(paragraph)
		if length+more > maxLength {
			packed = append(packed, strings.Join(paragraphs[start:i], "\n\n"))
			if i-start > overlap {
				start = i - overlap
			} else {
				start = i
			}
			length = 0
			for _, again := range paragraphs[start:i] {
				length += utf8.RuneCountInString(again)
			}
			for ; length+more > maxLength; start++ {
				length -= utf8.RuneCountInString(paragraphs[start])
			}
		}
		length += more
	}
	return append(packed, strings.Join(paragraphs[start:], "\n\n"))
}
