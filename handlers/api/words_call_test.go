package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/words"
)

type wordsReply struct {
	Lang, Version string
	Core          map[string]string
	Types         map[string]map[string]string
}

func wordsIn(t *testing.T, caller *member, language string) wordsReply {
	t.Helper()
	reply := sendWith(t, caller, getWords, "lang="+language, claims())
	apitest.Check(t, "words", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status for %s is %d, not 200", language, reply.Status)
	}
	var got wordsReply
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// Somebody with no account needs words on their first screen.
func TestWords(t *testing.T) {
	const count = "{count, plural, one {# made-up message} other {# made-up messages}}"
	core, err := words.Core()
	if err != nil {
		t.Fatal(err)
	}
	caller := &member{t: t, types: twoTypes(t)}
	for language, private := range map[string]string{
		"en": "Made up", "mi": "He mea hanga", "MI-nz": "He mea hanga", "fr": "Made up",
	} {
		got := wordsIn(t, caller, language)
		if got.Lang != language {
			t.Errorf("lang is %q, not %q as it was asked", got.Lang, language)
		}
		if len(got.Core) != len(core["en"]) || got.Core["label.inbox"] != "Inbox" {
			t.Errorf("core's words for %s are %q", language, got.Core)
		}
		if len(got.Types) != 2 || got.Types["madeup"]["name"] != "Made up" || got.Types["madeup"]["count"] != count ||
			got.Types["private"]["name"] != private || got.Types["private"]["count"] != count {
			t.Errorf("the types' words for %s are %q", language, got.Types)
		}
	}
}

func TestWordsHasTheVersionThatStartupGives(t *testing.T) {
	types := twoTypes(t)
	version := func() string {
		t.Helper()
		caller := &member{t: t, accounts: []string{"a1"}, types: types}
		var startup struct{ Words struct{ Version string } }
		if err := json.Unmarshal([]byte(send(t, caller, getStartup, claims()).Body), &startup); err != nil {
			t.Fatal(err)
		}
		for _, language := range []string{"en", "mi"} {
			if got := wordsIn(t, caller, language).Version; got != startup.Words.Version {
				t.Errorf("the version is %q for %s, and %q in startup", got, language, startup.Words.Version)
			}
		}
		return startup.Words.Version
	}
	was := version()
	types["madeup"] = strings.Replace(types["madeup"], `"icon":"message"`, `"icon":"envelope"`, 1)
	if version() != was {
		t.Error("another icon changes the version")
	}
	types["madeup"] = strings.Replace(types["madeup"], "Made up", "Other", 1)
	if version() == was {
		t.Error("another word leaves the version as it was")
	}
}

func TestWordsOfNoLanguage(t *testing.T) {
	caller := &member{t: t}
	for _, query := range []string{"", "lang=", "lang=e", "lang=en_NZ", "lang=en-", "lang=en-123456789", "lang=" + strings.Repeat("en-", 21) + "en", "language=en"} {
		reply := sendWith(t, caller, getWords, query, claims())
		if reply.Status != http.StatusBadRequest || !strings.Contains(reply.Body, `"invalidRequest"`) {
			t.Errorf("the status for %q is %d, not 400, or the kind is not invalidRequest", query, reply.Status)
		}
		apitest.Check(t, "words", reply)
	}
}

func TestWordsFailsIfTheTypesCannotBeRead(t *testing.T) {
	reply := sendWith(t, &member{t: t, broken: true}, getWords, "lang=en", claims())
	if reply.Status != http.StatusInternalServerError {
		t.Errorf("the status is %d, not 500", reply.Status)
	}
}
