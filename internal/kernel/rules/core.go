package rules

import (
	_ "embed"
	"encoding/json/v2"
)

//go:embed starting.json
var startingFile []byte

//go:embed after.json
var afterFile []byte

// StartingRule is a rule that an account starts with.
type StartingRule struct {
	Rule
	Rev int `json:"rev"` // goes up when a release changes its steps. An account's copy says which one it was made from
}

// Only a test changes these.
var (
	// Starting are the rules that each account gets a copy of. The copy is what runs, and the account's to change, so a
	// change here reaches only accounts that have none yet. The package ownrules keeps the copies.
	Starting = mustRead[StartingRule](startingFile)
	// After are core's own, which run after the others, whatever those did.
	After = mustRead[Rule](afterFile)
)

func mustRead[T any](data []byte) []T {
	var found []T
	if err := json.Unmarshal(data, &found, json.RejectUnknownMembers(true)); err != nil {
		panic("core's own rules can't be read") // the tests read the same files
	}
	return found
}
