// Package madeup names the accounts that the tests after a deployment use. Nothing in them is real,
// and a real account never has one of these IDs. rdk/made-up-rows.yaml names them too, as AWS holds the
// function that writes them to these.
package madeup

const (
	// Account is the one that the tests are a member of.
	Account = "madeup1"
	// OtherAccount is there to be refused: nobody is a member of it.
	OtherAccount = "madeup2"
	// Language is that of both.
	Language = "en"
	// AddressKind is the kind of the addresses that they own, which no type of message has.
	AddressKind = "madeup"
	// Address is one that Account owns.
	Address = "someone@madeup.example"
	// OtherAddress is one that OtherAccount owns: the pattern that a type asks about when nobody owns the
	// exact address.
	OtherAddress = "*@madeup.example"
)
