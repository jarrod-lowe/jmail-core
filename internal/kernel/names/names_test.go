package names

import (
	"strings"
	"testing"
)

// The tests of ownlabels have more cases of both.
func TestClean(t *testing.T) {
	for given, want := range map[string]string{
		" My \u00a0\n shop ": "My shop", "Cafe\u0301": "Café", strings.Repeat("é", 10): strings.Repeat("é", 10),
		strings.Repeat("e", 11): "", " ": "", "a\x00": "", "a\xff": "",
	} {
		if got, ok := Clean(given, 10); got != want || ok != (want != "") {
			t.Errorf("%q is %q, %t", given, got, ok)
		}
	}
}

func TestFolded(t *testing.T) {
	if Folded("STRASSE Cafe\u0301") != Folded("straße café") || Folded("a") == Folded("b") {
		t.Error("the same name in capitals is another, or two names are the same")
	}
}
