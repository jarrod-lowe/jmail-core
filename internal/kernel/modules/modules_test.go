package modules

import (
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules/manifest"
)

// A manifest that is wrong fails here, and not when mail comes in.
func TestTheModulesAreRight(t *testing.T) {
	if err := check(All); err != nil {
		t.Error(err)
	}
}

func TestCheck(t *testing.T) {
	good := All[0]
	noCode, unknown := good, good
	noCode.Run = nil
	unknown.Variables = []manifest.Variable{gives("a", "colour")}
	for name, all := range map[string][]Module{"two of one name": {good, All[1], good}, "no code": {noCode}, "an unknown kind": {unknown}} {
		if check(all) == nil {
			t.Errorf("%s: it isn't refused", name)
		}
	}
}
