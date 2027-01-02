package api

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/formclient"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
)

// withForms is a caller with two accounts, and with types that have a form and types that have none.
func withForms(t *testing.T) *member {
	t.Helper()
	types := twoTypes(t)
	maps.Copy(types, typesAre(t, madeuptype.Manifest(madeuptype.Sample), madeuptype.Manifest(madeuptype.Note)))
	return &member{t: t, accounts: []string{"a1", "a2"}, types: types}
}

// A client that knows only what core's document says can make the whole form.
func TestAClientCanMakeTheForms(t *testing.T) {
	started, words := send(t, withForms(t), getStartup, claims()), send(t, withForms(t), getWords, claims())
	apitest.Check(t, "startup", started)
	apitest.Check(t, "words", words)
	for _, account := range []string{"a1", "a2"} {
		for kind, want := range map[string]string{madeuptype.Sample: formclient.OfSample, madeuptype.Note: formclient.OfNote} {
			got, err := formclient.Form([]byte(started.Body), []byte(words.Body), account, kind)
			if err != nil || got != want {
				t.Errorf("in %s, the form of %s is\n%s\nwith the error %v", account, kind, got, err)
			}
		}
	}
	if _, err := formclient.Form([]byte(started.Body), []byte(words.Body), "a1", "madeup"); err == nil {
		t.Error("a type that nobody can create has a form")
	}
}

func TestStartupSaysWhatEachAccountCanCreate(t *testing.T) {
	for name, c := range map[string]struct {
		caller *member
		want   string
	}{
		"only types with a form": {withForms(t), `[{"create":false,"type":"sample","why":"notYet"},{"create":true,"type":"sampleNote"}]`},
		"no such types":          {&member{t: t, accounts: []string{"a1", "a2"}, types: twoTypes(t)}, `[]`},
	} {
		t.Run(name, func(t *testing.T) {
			reply := send(t, c.caller, getStartup, claims())
			apitest.Check(t, "startup", reply)
			var got struct {
				Accounts []struct{ Types json.RawMessage }
			}
			if err := json.Unmarshal([]byte(reply.Body), &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Accounts) != 2 || string(got.Accounts[0].Types) != c.want || string(got.Accounts[1].Types) != c.want {
				t.Errorf("the accounts are %s", reply.Body)
			}
		})
	}
}
