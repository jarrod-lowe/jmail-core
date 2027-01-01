package madeuptype

import "testing"

func TestTheManifestsAreGood(t *testing.T) {
	if err := Manifest("madeup").Validate(); err != nil {
		t.Error(err)
	}
	if err := WithVariables("madeup").Validate(); err != nil {
		t.Error(err)
	}
}
