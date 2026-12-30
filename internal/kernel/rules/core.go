package rules

import (
	_ "embed"
	"encoding/json/v2"
)

//go:embed starting.json
var startingFile []byte

//go:embed after.json
var afterFile []byte

// Only a test changes these.
var (
	// Starting are the rules for a message that arrives. Every account has the same, until step 6.14 of
	// docs/design/IMPLEMENTATION-PLAN.md gives each a copy to change.
	Starting = mustRead(startingFile)
	// After are core's own, which run after the others, whatever those did.
	After = mustRead(afterFile)
)

func mustRead(data []byte) []Rule {
	var found []Rule
	if err := json.Unmarshal(data, &found, json.RejectUnknownMembers(true)); err != nil {
		panic("core's own rules can't be read") // the tests read the same files
	}
	return found
}
