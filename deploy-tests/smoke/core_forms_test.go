// These are the tests of what a client needs to make the form of a type: startup, and the words. The pipeline runs them
// against each environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/formclient"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

func TestAClientCanMakeTheFormsOfMadeUpTypes(t *testing.T) {
	beMember(t)
	for _, name := range []string{madeuptype.Sample, madeuptype.Note} {
		register(t, name, madeuptype.Manifest(name))
	}
	started, words := loggedIn(t).Startup(smoke.CoreStartupRequest{}), askWords(loggedIn(t), "en")
	started.Answered()
	words.Answered()
	fits(t, "startup", started)
	fits(t, "words", words)
	if started.Status != http.StatusOK || words.Status != http.StatusOK {
		t.Fatalf("the statuses of startup and words are %d and %d, not 200", started.Status, words.Status)
	}
	for name, want := range map[string]string{madeuptype.Sample: formclient.OfSample, madeuptype.Note: formclient.OfNote} {
		got, err := formclient.Form(started.Body, words.Body, madeup.Account, name)
		if err != nil {
			t.Errorf("the form of %s: %v", name, err)
		} else if got != want {
			t.Errorf("the form of %s isn't what its manifest says", name)
		}
	}
}
