package madeuptype

import (
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
)

func TestTheManifestsAreGood(t *testing.T) {
	for name, hasForm := range map[string]bool{"madeup": false, Sample: true, Note: true} {
		m := Manifest(name)
		if err := m.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if m.Type != name || (m.Compose != nil) != hasForm {
			t.Errorf("%s is %+v", name, m)
		}
	}
	if Manifest(Note).Audience != contract.AudienceAccount {
		t.Error("others could see a made-up note")
	}
	if err := WithVariables("madeup").Validate(); err != nil {
		t.Error(err)
	}
}
