package enrich

// Happened is an event from core's log: which commit it was, and what happened in it. "Events from core" in
// docs/design/architecture/TYPE-CONTRACT.md describes it. It has IDs only.
type Happened struct {
	Account string `json:"account"` // never log it
	Commit  string `json:"commit"`
	// CorrelationID is the delivery that the commit came from. It is empty if it came from none.
	CorrelationID string  `json:"correlationId"`
	Events        []Event `json:"events"`
}

// Event is one thing that happened. A commit can have several, also of other names.
type Event struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	MessageID string `json:"messageId"`
	ThreadID  string `json:"threadId"`
}
