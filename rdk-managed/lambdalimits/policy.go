package lambdalimits

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// MaxPolicy is AWS STS's limit on the policy of GetScopedCredentials, in characters.
const MaxPolicy = 2048

const (
	maxValue = 256 // characters, as they are in JSON
	// wildcards are IAM's. A $ begins a policy variable of IAM's.
	wildcards = "*?"
	special   = wildcards + "$"
)

var (
	valueName  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
	connection = regexp.MustCompile(`^env:[A-Z][A-Z0-9_]*$`) // not _X_AMZN_TRACE_ID, which a caller can choose
)

// policy is a template of a policy, taken apart once. So a value that is filled in is never
// looked at for placeholders.
type policy struct {
	pieces     []piece
	separators []string // for each value, what is directly beside its placeholders
}

// piece is either a part of the policy as it is, in JSON, or the place of a value.
type piece struct {
	text  string
	value int // an index, or -1
}

// parsePolicy also gets what a variable of the environment has.
func parsePolicy(template string, values []Value, variable func(name string) (string, error)) (*policy, error) {
	index := map[string]int{}
	for i, v := range values {
		if !valueName.MatchString(v.name) || v.source == nil {
			return nil, fmt.Errorf("%q is not a name of a value: it is a letter, and then letters, digits, _ and -", v.name)
		}
		if _, ok := index[v.name]; ok {
			return nil, fmt.Errorf("the value %q is there twice", v.name)
		}
		index[v.name] = i
	}
	if len(values) == 0 {
		return nil, errors.New("it has no value of the caller, so it would be the same for all")
	}

	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(template)); err != nil {
		return nil, fmt.Errorf("the policy is not JSON: %w", err)
	}
	b := compact.Bytes()
	if b[0] != '{' {
		return nil, errors.New("the policy has to be a JSON object")
	}

	p := &policy{separators: make([]string, len(values))}
	used := make([]bool, len(values))
	for len(b) > 0 {
		start := bytes.IndexByte(b, '"')
		if start < 0 {
			p.add(string(b))
			break
		}
		end := start + 1
		for ; b[end] != '"'; end++ {
			if b[end] == '\\' {
				end++
			}
		}
		end++
		// The text as IAM reads it, so that no escape can hide what is in it.
		var text string
		if err := json.Unmarshal(b[start:end], &text); err != nil {
			return nil, fmt.Errorf("the policy is not JSON: %w", err)
		}
		isKey := end < len(b) && b[end] == ':'
		if isKey && strings.Contains(text, "$") {
			return nil, fmt.Errorf("the key %q of the policy cannot have a placeholder", text)
		}
		p.add(string(b[:start]) + `"`)
		if err := p.addText(text, index, used, variable); err != nil {
			return nil, fmt.Errorf("the text %q of the policy: %w", text, err)
		}
		p.add(`"`)
		b = b[end:]
	}
	for i, v := range values {
		if !used[i] {
			return nil, fmt.Errorf("the policy does not use the value %q", v.name)
		}
	}
	return p, nil
}

// add adds what stays as it is.
func (p *policy) add(text string) {
	if n := len(p.pieces); n > 0 && p.pieces[n-1].value < 0 {
		p.pieces[n-1].text += text
		return
	}
	p.pieces = append(p.pieces, piece{text, -1})
}

// addText adds a text of the policy, which can have placeholders.
func (p *policy) addText(text string, index map[string]int, used []bool, variable func(name string) (string, error)) error {
	if !printable(text) {
		return errors.New("only printable ASCII characters can be in a policy")
	}
	rest, before := text, ""
	for {
		literal, after, found := strings.Cut(rest, "${")
		if strings.Contains(literal, "$") {
			return errors.New("it has a $ that begins no placeholder")
		}
		p.add(escape(literal))
		if !found {
			return nil
		}
		name, next, closed := strings.Cut(after, "}")
		if !closed {
			return errors.New("it has a $ that begins no placeholder")
		}
		if literal != "" {
			before = literal[len(literal)-1:]
		}
		following := next[:min(1, len(next))]
		if following != "" && strings.Contains(wildcards, following) {
			return fmt.Errorf("it has a wildcard directly after ${%s}, which would reach what only begins like it", name)
		}

		if i, ok := index[name]; ok {
			if before != "" && strings.Contains(wildcards, before) {
				return fmt.Errorf("it has a wildcard directly before ${%s}, which would reach what only ends like it", name)
			}
			if before == "}" && literal == "" || following == "$" {
				return fmt.Errorf("${%s} is directly beside another placeholder: put a character between them", name)
			}
			if letterOrDigit(before) || letterOrDigit(following) {
				return fmt.Errorf("${%s} is directly beside a letter or digit, which cannot separate it", name)
			}
			p.pieces = append(p.pieces, piece{value: i})
			p.separators[i] += before + following
			used[i] = true
		} else if connection.MatchString(name) {
			value, err := variable(strings.TrimPrefix(name, "env:"))
			if err != nil {
				return err
			}
			p.add(escape(value))
		} else {
			return fmt.Errorf("it has the placeholder %q, which is neither one of the values nor env: with the name of an environment variable", name)
		}
		rest, before = next, "}"
	}
}

// connectionValue is what the environment, which rdk sets, says of a connection.
func connectionValue(name string) (string, error) {
	value := os.Getenv(name)
	switch {
	case value == "":
		return "", fmt.Errorf("the environment variable %s is not set", name)
	case !printable(value) || strings.ContainsAny(value, special):
		return "", fmt.Errorf("the environment variable %s has a wildcard, a $, or a character that is not printable ASCII: put wildcards in the policy itself", name)
	}
	return value, nil
}

// check says why the text cannot be the value.
func (p *policy) check(value int, text string) error {
	switch {
	case text == "":
		return refused("it is missing or empty")
	case len(escape(text)) > maxValue:
		return refused(fmt.Sprintf("it is longer than %d characters, as JSON has it", maxValue))
	case !printable(text):
		return refused("it has a character that is not printable ASCII")
	case strings.ContainsAny(text, special):
		return refused("it has one of the characters " + special)
	case text == "." || text == "..":
		return refused("some programs take it for a folder, and change the path")
	case strings.ContainsAny(text, p.separators[value]):
		return refused("it has a character that separates it from the rest of the policy")
	}
	return nil
}

// length is how long the policy is if every value has n characters.
func (p *policy) length(n int) int {
	total := 0
	for _, piece := range p.pieces {
		if piece.value < 0 {
			total += len(piece.text)
		} else {
			total += n
		}
	}
	return total
}

// fill returns the policy with the values, which check has accepted.
func (p *policy) fill(values []string) (string, error) {
	var b strings.Builder
	for _, piece := range p.pieces {
		if piece.value < 0 {
			b.WriteString(piece.text)
		} else {
			b.WriteString(escape(values[piece.value]))
		}
	}
	if b.Len() > MaxPolicy { // all of it is ASCII, so bytes are characters
		return "", fmt.Errorf("the policy is %d characters with the values filled in, and AWS allows %d", b.Len(), MaxPolicy)
	}
	return b.String(), nil
}

// escape makes the text a part of a JSON string. It has to be printable ASCII.
func escape(text string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text)
}

func printable(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r > '~' })
}

func letterOrDigit(s string) bool {
	return s != "" && (s[0] >= '0' && s[0] <= '9' || s[0] >= 'a' && s[0] <= 'z' || s[0] >= 'A' && s[0] <= 'Z')
}
