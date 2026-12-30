// These are the tests of words, a call of the API core, and of what startup says of the types and their words. The
// pipeline runs them against each environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// The table has other made-up types too, which stay from earlier runs.
package smoke_test

import (
	"cmp"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

type wordsReply struct {
	Lang    string                       `json:"lang"`
	Version string                       `json:"version"`
	Core    map[string]string            `json:"core"`
	Types   map[string]map[string]string `json:"types"`
}

func askWords(client smoke.CoreClient, language string) *deploytest.Reply {
	return client.Words(smoke.CoreWordsRequest{Query: url.Values{"lang": {language}}})
}

// wordsIn gives the words, which must have some of core's.
func wordsIn(t *testing.T, language string) wordsReply {
	t.Helper()
	reply := askWords(loggedIn(t), language)
	reply.Answered()
	fits(t, "words", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status of words is %d, not 200", reply.Status)
	}
	var got wordsReply
	reply.JSON(&got)
	if got.Lang != language || got.Core["label.inbox"] == "" || got.Core["error.notFound"] == "" {
		t.Errorf("the words for %s don't have core's own, or are for another language", language)
	}
	return got
}

// Core has only English, and nobody will write Klingon, so that gives English. This needs no made-up rows, and so no account.
func TestCoreWordsAreInEnglishIfThereAreNoOthers(t *testing.T) {
	english, unknown := wordsIn(t, "en"), wordsIn(t, "tlh")
	if !reflect.DeepEqual(unknown.Core, english.Core) || !reflect.DeepEqual(unknown.Types, english.Types) {
		t.Error("the words for a language that there are none in aren't the English ones")
	}
	if unknown.Version != english.Version {
		t.Error("the version isn't the same for each language")
	}
}

func TestCoreGivesARegisteredTypeAndItsWords(t *testing.T) {
	beType(t)
	manifest := madeuptype.Manifest(madeUpType)

	started, words := startup(t), wordsIn(t, "en")
	if words.Version != started.Words.Version || !slices.Contains(started.Words.Languages, "en") {
		t.Error("startup doesn't give the version of the words, or doesn't have English among the languages")
	}
	if !reflect.DeepEqual(words.Types[madeUpType], manifest.Words["en"]) {
		t.Error("the words of the made-up type aren't those that it registered with")
	}

	i := slices.IndexFunc(started.Types, func(m messageType) bool { return m.Type == madeUpType })
	if i < 0 {
		t.Fatal("startup doesn't list the made-up type")
	}
	want := messageType{
		Type: madeUpType, Icon: string(manifest.Icon), Tone: string(manifest.Tone), Audience: string(manifest.Audience),
		AddressKinds: manifest.AddressKinds,
	}
	if !reflect.DeepEqual(started.Types[i], want) {
		t.Error("startup doesn't give the public parts of the made-up type as it registered them")
	}
	if !slices.IsSortedFunc(started.Types, func(a, b messageType) int { return cmp.Compare(a.Type, b.Type) }) {
		t.Error("the types aren't in the order of their names")
	}
}

func TestCoreWordsOfNoLanguage(t *testing.T) {
	reply := askWords(loggedIn(t), "en_NZ")
	reply.Answered()
	fits(t, "words", reply)
	wrongAt(t, reply, http.StatusBadRequest, "invalidRequest", "query", "lang")
}

func TestCoreWordsNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply { return askWords(client, "en") })
}
