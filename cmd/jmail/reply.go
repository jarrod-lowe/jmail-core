package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// printReply writes a reply as it came, for a program. A person gets it laid out, and safe to show on a terminal.
func (o outside) printReply(out io.Writer, body []byte) error {
	if len(body) == 0 {
		return nil
	}
	if !o.terminal(out) {
		_, err := out.Write(body)
		return err
	}
	var laidOut bytes.Buffer // in the order it came, and with the numbers as they were written
	if json.Indent(&laidOut, bytes.TrimSpace(body), "", "  ") != nil {
		_, err := fmt.Fprintf(out, "The reply isn't JSON. It starts with: %s\n", printable(string(body)))
		return err
	}
	_, err := out.Write(append(showHidden(laidOut.Bytes()), '\n'))
	return err
}

// showHidden writes what a terminal obeys, and what can't be seen or turns text round, as JSON codes such as \u202e.
// A person has to see what is really there, as anyone can send them mail. It is still the same JSON, as only text in
// quotes can have such characters.
func showHidden(laidOut []byte) []byte {
	shown := make([]byte, 0, len(laidOut))
	for len(laidOut) > 0 {
		r, size := utf8.DecodeRune(laidOut)
		broken := r == utf8.RuneError && size == 1
		switch {
		case r == '\n' || unicode.IsPrint(r) && !broken:
			shown = append(shown, laidOut[:size]...)
		case r > 0xffff:
			high, low := utf16.EncodeRune(r)
			shown = fmt.Appendf(shown, `\u%04x\u%04x`, high, low)
		default:
			shown = fmt.Appendf(shown, `\u%04x`, r)
		}
		laidOut = laidOut[size:]
	}
	return shown
}

// isTerminal says so of other devices too, which only means that they get what a person would.
func isTerminal(out io.Writer) bool {
	file, ok := out.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err != nil || info.Mode()&os.ModeCharDevice != 0
}
