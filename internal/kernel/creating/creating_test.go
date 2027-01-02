package creating

import (
	"testing"

	"github.com/jarrod-lowe/jmail-core/contract"
)

func TestOnlyWhatIsSavedCanBeCreated(t *testing.T) {
	if can, why := Can(&contract.Compose{Finish: contract.FinishSave}); !can || why != "" {
		t.Errorf("a type that saves gives %t and %q", can, why)
	}
	if can, why := Can(&contract.Compose{Finish: contract.FinishSend}); can || why != NotYet {
		t.Errorf("a type that sends gives %t and %q", can, why)
	}
}
