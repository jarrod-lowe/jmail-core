// Package labels has the labels that every account has, which are core's own. "Labels" in ORGANISING.md says what core
// knows about one.
package labels

import (
	_ "embed"
	"encoding/json/v2"
	"slices"
)

// The labels that core's code has to name. The others are only in labels.json. Only core puts on All and Unread, which are
// worked out from a thread's row and aren't among its labels.
const (
	Inbox  = "inbox"
	Trash  = "trash"
	Spam   = "spam"
	All    = "all"
	Unread = "unread"
)

// place is the set that a thread has exactly one label from.
const place = "place"

// Label is what core knows about a label.
type Label struct {
	ID         string `json:"id"`
	Set        string `json:"set"`        // a thread has exactly one label from a set. Most labels are in none
	NeedsTimer bool   `json:"needsTimer"` // by hand, it can only be put on with a timer
	AfterTimer bool   `json:"afterTimer"` // where a thread goes when its timer comes. One place is that
	ByHand     bool   `json:"byHand"`     // a person can put it on a thread and take it off. A thread is moved to a place instead
	Counted    bool   `json:"counted"`    // startup says how many threads it has. Those that only grow would cost ever more
	// These are suggestions for a client. Core does nothing with them but pass them on.
	Icon string `json:"icon"`
	Tab  string `json:"tab"` // the tab to show it under, which it shares with others. Most have none
}

//go:embed labels.json
var file []byte

// BuiltIn are all of them, in the order that a client may show them in. Only a test changes it.
var BuiltIn = mustRead(file)

func mustRead(data []byte) []Label {
	var found []Label
	if err := json.Unmarshal(data, &found, json.RejectUnknownMembers(true)); err != nil {
		panic("core's own labels can't be read") // the tests read the same file
	}
	return found
}

// Is says whether there is such a label.
func Is(id string) bool {
	return slices.ContainsFunc(BuiltIn, func(l Label) bool { return l.ID == id })
}

// IsByHand says whether a person can put a label on a thread, and take it off. It isn't so for a place, as a thread is moved
// to one, nor for what core works out.
func IsByHand(id string) bool {
	return slices.ContainsFunc(BuiltIn, func(l Label) bool { return l.ID == id && l.ByHand })
}

// Counted are the IDs of the labels that startup counts the threads of, in the same order.
func Counted() []string {
	var ids []string
	for _, l := range BuiltIn {
		if l.Counted {
			ids = append(ids, l.ID)
		}
	}
	return ids
}

// Places are the labels that a thread has exactly one of, in the order that a client may show them in.
func Places() []Label {
	return slices.DeleteFunc(slices.Clone(BuiltIn), func(l Label) bool { return l.Set != place })
}

// IsPlace says whether a label is a place.
func IsPlace(id string) bool {
	return slices.ContainsFunc(BuiltIn, func(l Label) bool { return l.ID == id && l.Set == place })
}

// IsPlaceByHand says whether a client should offer to move threads there. A place that needs a timer isn't one until step 6.25
// brings threads back, though the call takes it.
func IsPlaceByHand(id string) bool {
	return slices.ContainsFunc(BuiltIn, func(l Label) bool { return l.ID == id && l.Set == place && !l.NeedsTimer })
}

// NeedsTimer says whether a label is a place that a person can move a thread to only with a timer.
func NeedsTimer(id string) bool {
	return slices.ContainsFunc(BuiltIn, func(l Label) bool { return l.ID == id && l.Set == place && l.NeedsTimer })
}

// AfterTimer is the ID of the place where a thread goes when its timer comes.
func AfterTimer() string {
	for _, l := range BuiltIn {
		if l.AfterTimer {
			return l.ID
		}
	}
	return Inbox // a test checks that there is one
}
