// Package live has the messages of the live updates live. The code that sends them is in rdk-managed/live-updates/live, and
// has these types too.
package live

// Changes is a message to everyone who listens to one account. It has IDs only, and never anything from mail: whoever lost
// access may hear it until their connection ends. A client fetches the threads that it names.
type Changes struct {
	Threads []string `json:"threads"` // the IDs of the threads that changed
}
