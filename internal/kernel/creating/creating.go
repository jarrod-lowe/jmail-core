// Package creating says which types of message a person can create. "Message types" in PROTOCOL.md describes what a client gets.
package creating

import "github.com/jarrod-lowe/jmail-core/contract"

// WhyNot is the code of a reason that a type can't be created. Core has a phrase for each, which starts with "why.".
type WhyNot string

// NotYet is for what core can't do yet.
const NotYet WhyNot = "notYet"

// Reasons gives every code.
func Reasons() []WhyNot { return []WhyNot{NotYet} }

// Can says whether a person can create a message of a type that has a form, and if not, why.
func Can(form *contract.Compose) (can bool, why WhyNot) {
	// Sending comes in step 12.4 of the plan. Then the account also needs an address to send from.
	if form.Finish != contract.FinishSave {
		return false, NotYet
	}
	return true, ""
}
