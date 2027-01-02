package ingest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/registry"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
)

const putManifest = "PUT /sys/v1/types/{type}/manifest"

// manifestJSON is the made-up type's manifest, with this change if there is one.
func manifestJSON(t *testing.T, change func(m *contract.Manifest)) string {
	t.Helper()
	m := madeuptype.Manifest("madeup")
	if change != nil {
		change(&m)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func registered(t *testing.T) apitest.Reply {
	t.Helper()
	return sendWith(t, putManifest, dynamotest.NewTable(t, dynamotest.Faults{}).Config(), "a1", manifestJSON(t, nil))
}

// Each case comes after a good manifest, and says which icon core has then.
func TestPutManifest(t *testing.T) {
	const old, changed = contract.IconMessage, contract.IconEnvelope
	invalid := func(place string) string {
		return `{"error":{"fields":[{"in":"body","name":"` + place + `"}],"kind":"invalidRequest"}}`
	}
	for name, tc := range map[string]struct {
		change func(m *contract.Manifest)
		edit   func(body string) string
		status int
		want   string
		icon   contract.Icon
	}{
		"the same again":           {nil, nil, http.StatusNoContent, "", old},
		"a new one":                {func(m *contract.Manifest) { m.Icon = changed }, nil, http.StatusNoContent, "", changed},
		"another's type":           {func(m *contract.Manifest) { m.Type, m.Icon = "other", changed }, nil, http.StatusBadRequest, invalid("/type"), old},
		"without kinds of address": {func(m *contract.Manifest) { m.Icon, m.AddressKinds = changed, nil }, nil, http.StatusNoContent, "", changed},
		"another audience": {
			func(m *contract.Manifest) { m.Audience, m.Icon = contract.AudienceAccount, changed }, nil,
			http.StatusConflict, `{"error":{"fields":[{"in":"body","name":"/audience"}],"kind":"conflict"}}`, old,
		},
		"an icon that there isn't": {
			func(m *contract.Manifest) { m.Icon = "gone" }, nil,
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":"/icon"}]}}`, old,
		},
		"an unknown field": {
			nil, func(body string) string { return strings.Replace(body, "{", `{"extra":1,`, 1) },
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":""}]}}`, old,
		},
		"an unknown phrase": {
			func(m *contract.Manifest) { m.Words["en"]["extra"] = "a" }, nil, http.StatusBadRequest, invalid("/words/en"), old,
		},
		// Rules of the contract that the API's document doesn't have.
		"no English": {
			func(m *contract.Manifest) { m.Words = map[string]map[string]string{"mi": m.Words["en"]} }, nil,
			http.StatusBadRequest, invalid("/words"), old,
		},
		"English without a phrase": {
			func(m *contract.Manifest) { delete(m.Words["en"], contract.PhraseCount) }, nil, http.StatusBadRequest, invalid("/words/en"), old,
		},
		"a language that there isn't": {
			func(m *contract.Manifest) { m.Words["xx-YY"] = map[string]string{} }, nil, http.StatusBadRequest, invalid("/words/xx-YY"), old,
		},
		"variables": {withScan, nil, http.StatusNoContent, "", changed},
		"a kind of variable that there isn't": {
			func(m *contract.Manifest) { withScan(m); m.Variables[0].Kind = "thread" }, nil,
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":"/variables/0/kind"}]}}`, old,
		},
		"a variable without its name": {
			func(m *contract.Manifest) { withScan(m); delete(m.Words["en"], contract.PhraseVariable("scan")) }, nil,
			http.StatusBadRequest, invalid("/words/en/variable.scan"), old,
		},
		"a form": {withForm, nil, http.StatusNoContent, "", changed},
		"a field that there isn't": {
			func(m *contract.Manifest) { withForm(m); m.Compose.Fields[0].Field = "colour" }, nil,
			http.StatusBadRequest, `{"error":{"kind":"invalidRequest","fields":[{"in":"body","name":"/compose/fields/0/field"}]}}`, old,
		},
		"a form that sends to nobody": {
			func(m *contract.Manifest) { withForm(m); m.Compose.Fields = m.Compose.Fields[1:] }, nil,
			http.StatusBadRequest, invalid("/compose/fields"), old,
		},
		"a private type that sends": {
			func(m *contract.Manifest) { withForm(m); m.Audience = contract.AudienceAccount }, nil,
			http.StatusBadRequest, invalid("/compose/finish"), old,
		},
		"a phrase without its placeholder": {
			func(m *contract.Manifest) { m.Words["en"][contract.PhraseCount] = "Some" }, nil,
			http.StatusBadRequest, invalid("/words/en/count"), old,
		},
	} {
		t.Run(name, func(t *testing.T) {
			config := dynamotest.NewTable(t, dynamotest.Faults{}).Config()
			if reply := sendWith(t, putManifest, config, "a1", manifestJSON(t, nil)); reply.Status != http.StatusNoContent {
				t.Fatalf("the first reply is %d %s", reply.Status, reply.Body)
			}
			body := manifestJSON(t, tc.change)
			if tc.edit != nil {
				body = tc.edit(body)
			}
			reply := sendWith(t, putManifest, config, "a1", body)
			if reply.Status != tc.status || reply.Body != tc.want {
				t.Errorf("the reply is %d %s", reply.Status, reply.Body)
			}
			apitest.Check(t, "putManifest", reply)
			kept, err := registry.Read(t.Context(), dynamodb.NewFromConfig(config), "main", "madeup")
			if err != nil || kept.Icon != tc.icon || kept.Audience != contract.AudienceParticipants {
				t.Errorf("core has %+v, with the error %v", kept, err)
			}
		})
	}
}

// withForm gives the manifest the form of another made-up type, and another icon to tell it by.
func withForm(m *contract.Manifest) {
	name := m.Type
	*m = madeuptype.Manifest(madeuptype.Sample)
	m.Type, m.Icon = name, contract.IconEnvelope
}

// withScan gives the manifest a choice, and another icon to tell it by.
func withScan(m *contract.Manifest) {
	m.Icon, m.Variables = contract.IconEnvelope, []contract.Variable{{Key: "scan", Kind: contract.KindChoice, Values: []string{"clean"}}}
	for name, phrase := range map[string]string{
		contract.PhraseAbout: "What was found.", contract.PhraseVariable("scan"): "scan", contract.PhraseAboutVariable("scan"): "What a scan found.",
		contract.PhraseValue("scan", "clean"): "clean",
	} {
		m.Words["en"][name] = phrase
	}
}

// No type can have the name of a module of core's, or of something else that values have in front, whatever path it registers at.
func TestTheNamesThatNoTypeCanHave(t *testing.T) {
	names := []string{"my", "trigger", "joinThread"}
	for _, m := range modules.All {
		names = append(names, m.Module)
	}
	for _, name := range names {
		body := manifestJSON(t, func(m *contract.Manifest) { m.Type = name })
		caller := &limited{t: t, aws: dynamotest.NewTable(t, dynamotest.Faults{}).Config(), account: "a1"}
		reply := sendOf(t, caller, putManifest, name, "a1", body)
		if reply.Status != http.StatusBadRequest || !strings.Contains(reply.Body, `"/type"`) {
			t.Errorf("registering %s gives %d %s", name, reply.Status, reply.Body)
		}
	}
}

func TestPutManifestWhenAWSFails(t *testing.T) {
	reply := send(t, putManifest, func(dynamotest.Request) (int, string) { return dynamotest.Denied() }, manifestJSON(t, nil))
	if reply.Status != http.StatusInternalServerError {
		t.Errorf("the status is %d", reply.Status)
	}
	apitest.Check(t, "putManifest", reply)
}

// rdk refuses a body over a size that it works out from the patterns in the document. It mustn't be under the contract's.
func TestTheBiggestManifestIsTaken(t *testing.T) {
	body := manifestJSON(t, func(m *contract.Manifest) {
		// English for each of enough regions, in letters of 4 bytes.
		for n := 0; len(m.Words) < 63; n++ {
			tag := "en-" + string([]byte{'A' + byte(n/26), 'A' + byte(n%26)})
			if contract.CheckPhrase(tag, "a", nil) == nil { // there is such a region
				m.Words[tag] = map[string]string{contract.PhraseName: strings.Repeat("😀", 1000)}
			}
		}
	})
	if len(body) < 240_000 || len(body) > contract.MaxManifestBytes {
		t.Fatalf("the manifest has %d bytes", len(body))
	}
	if reply := sendWith(t, putManifest, dynamotest.NewTable(t, dynamotest.Faults{}).Config(), "a1", body); reply.Status != http.StatusNoContent {
		t.Errorf("the reply is %d %s", reply.Status, reply.Body)
	}
	if most := apitest.MaxBytes(t, "ingest", "putManifest"); most <= contract.MaxManifestBytes {
		t.Errorf("rdk takes only %d bytes", most)
	}
}

// The API's document has the contract's manifest written out again too.
func TestTheDocumentHasTheContractsManifest(t *testing.T) {
	sameSchema(t, "Manifest", contract.ManifestSchema(), func(want map[string]any) {
		// What rdk can't check. TestPutManifest shows that core's code does.
		words := without(t, want, "words", "propertyNames", "properties", "required")
		phrases := without(t, map[string]any{"properties": words}, "additionalProperties", "propertyNames", "properties")
		words["additionalProperties"] = phrases
		without(t, without(t, want, "compose"), "addressFormats", "propertyNames")
	})
}
