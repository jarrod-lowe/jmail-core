package smoke_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

// A message with the most addresses that an envelope can have is stored. It leaves 1,000 rows that nothing may delete yet, so
// it runs only when asked:
//
//	RECIPIENTS_PROOF=all rdk-managed/pipeline/deploy-tests.sh test
//
// That runs the other tests too. Its writes cost less than a tenth of a US cent. No call gives the messages of an address
// yet, so the rows themselves have to be looked at.
func TestCoreCommitMessageTo1000(t *testing.T) {
	if os.Getenv("RECIPIENTS_PROOF") != "all" {
		t.Skip("it runs only when asked, with RECIPIENTS_PROOF=all")
	}
	beType(t)
	m := newMessage(t)
	m.uploadAll(t, "")
	request := m.request(madeup.Account, "d1")
	body := request.Body.(map[string]any)
	people := body["participants"].([]any)
	for n := len(people); n < 1000; n++ {
		people = append(people, map[string]any{"role": "to", "address": map[string]any{
			"kind": madeup.AddressKind, "value": fmt.Sprintf("recipient%03d@madeup.example", n),
		}})
	}
	body["participants"] = people
	start := time.Now()
	got := storedAt(t, smoke.Core(t).CommitMessage(request))
	t.Logf("message %s, to recipient001 to recipient999, was stored in %s", got.MessageID, time.Since(start).Round(time.Millisecond))
}
