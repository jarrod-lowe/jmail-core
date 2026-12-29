package httpapi

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// The limits of a body, beside its size. The library that checks it has none, and
// encoding/json only one of 10000 levels.
const (
	maxDepth = 64
	// maxValues keeps the time and memory of a check in bounds. The library makes an error
	// for each wrong value, and an exact fraction of each number, some of them many times.
	maxValues = 20_000
	// maxDigits is the length of a number. A float64 needs no more than 309 digits.
	maxDigits = 400
)

// parseJSON reads a body for the library, once it is known to be small enough. The second
// result says why it cannot be read, after "The body".
func parseJSON(raw []byte) (any, string) {
	if why := tooMuch(raw); why != "" {
		return nil, why
	}
	// encoding/json would put another character in the place of bytes that are not text.
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil || !utf8.Valid(raw) {
		return nil, "is not valid JSON"
	}
	return value, ""
}

// tooMuch looks for what costs too much to check, without reading the values. It takes
// the bytes for JSON; if they are not, reading them says so.
func tooMuch(raw []byte) string {
	depth, values := 0, 1
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case c == '"':
			for i++; i < len(raw) && raw[i] != '"'; i++ {
				if raw[i] == '\\' {
					i++
				}
			}
		case c == '[' || c == '{':
			depth++
			values++
		case c == ']' || c == '}':
			depth--
		case c == ',':
			values++
		case c == '-' || c >= '0' && c <= '9':
			start := i
			for i+1 < len(raw) && strings.IndexByte("0123456789+-.eE", raw[i+1]) >= 0 {
				i++
			}
			if !isSaneNumber(string(raw[start : i+1])) {
				return "has a number that is too large, too small or too long"
			}
		}
		if depth > maxDepth {
			return "is nested too deeply"
		}
		if values > maxValues {
			return "has too many values"
		}
	}
	return ""
}

// isSaneNumber reports whether a number fits a float64, neither infinite nor lost to zero.
// The library computes with exact fractions: 1e999999 takes a megabyte and a lot of time,
// and at 1e999999999 it gives up with a panic.
func isSaneNumber(text string) bool {
	if len(text) > maxDigits {
		return false
	}
	f, err := strconv.ParseFloat(text, 64)
	digits, exponent, _ := strings.Cut(strings.ToLower(text), "e")
	// The exponent of a zero can be anything, and the library panics at a long one too.
	return err == nil && len(exponent) <= 5 && (f != 0 || !strings.ContainsAny(digits, "123456789"))
}
