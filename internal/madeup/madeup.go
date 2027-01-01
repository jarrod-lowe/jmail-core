// Package madeup names the accounts and the user that the tests after a deployment use. Nothing in them is real,
// and no real one ever has one of these IDs. rdk/made-up-rows.yaml names them too, as AWS holds the
// function that writes them to these.
package madeup

const (
	// Account is the one that the tests are a member of, and use but for what ProofAccount is for.
	Account = "madeup1"
	// OtherAccount is there to be refused: nobody is a member of it.
	OtherAccount = "madeup2"
	// ProofAccount is the one for the proof of search with many messages, which would change what the other tests find in
	// theirs. They are in it only once somebody has run that.
	ProofAccount = "madeup4"
	// ProofAccountName is what it is called.
	ProofAccountName = "Search proof"
	// ProofAddress is the one that it owns.
	ProofAddress = "proof@madeup.example"
	// User is who the logins for tests belong to. It is a member of Account and ProofAccount.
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
	// BrowserAccount is the one for the browser tests of a client. It is apart, as those tests change what is in it, and
	// the others compare what is in theirs.
	BrowserAccount = "madeup3"
	// BrowserUser is who the login for the browser tests belongs to. It is a member of BrowserAccount only.
	BrowserUser = "madeupbrowser"
	// BrowserUserName is what it is called.
	BrowserUserName = "Billie Browser"
	// BrowserAccountName is what BrowserAccount is called.
	BrowserAccountName = "Browser tests"
	// BrowserAddress is the one that BrowserAccount owns.
	BrowserAddress = "browser@madeup.example"
	// BrowserSubject is the subject of the only message in BrowserAccount. jmail-web's browser test looks for these exact
	// words, and for BrowserText, so change them there too. A message that is stored stays as it is.
	BrowserSubject = "The kettle is on"
	// BrowserText is a sentence of that message.
	BrowserText = "Tea is at four, and the blue teapot is yours."
	// CheckFile is the file that the checks of the limits try to read, in the folder of an account's files. The one for
	// ingest adds it, and the one for api only tries to read it.
	CheckFile = "limits-check/file"
)
