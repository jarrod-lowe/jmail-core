// Package madeup names the accounts and the user that the tests after a deployment use. Nothing in them is real,
// and no real one ever has one of these IDs. rdk/made-up-rows.yaml names them too, as AWS holds the
// function that writes them to these.
package madeup

const (
	// Account is the one that the tests are a member of.
	Account = "madeup1"
	// OtherAccount is there to be refused: nobody is a member of it.
	OtherAccount = "madeup2"
	// User is who the logins for tests belong to. It is a member of Account.
	User = "madeupuser"
	// UserName is what it is called.
	UserName = "Sam Sample"
	// AccountName is what Account is called.
	AccountName = "Made up"
	// OtherAccountName is what OtherAccount is called.
	OtherAccountName = "Also made up"
	// Language is that of both.
	Language = "en"
	// AddressKind is the kind of the addresses that they own, which no type of message has.
	AddressKind = "madeup"
	// Address is one that Account owns.
	Address = "someone@madeup.example"
	// OtherAddress is one that OtherAccount owns: the pattern that a type asks about when nobody owns the
	// exact address.
	OtherAddress = "*@madeup.example"
	// CheckFile is the file that the checks of the limits try to read, in the folder of an account's files. The one for
	// ingest adds it, and the one for api only tries to read it.
	CheckFile = "limits-check/file"
)
