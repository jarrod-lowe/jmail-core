package deploytest

import (
	"encoding/json"
	"net/http"
	"testing"
)

// Reply is the answer to a request, from the function or from AWS.
type Reply struct {
	Status int
	Header http.Header
	Body   []byte

	t        testing.TB
	call     string
	head     bool
	unsigned bool
	login    bool // the call takes a login token
	open     bool // anyone may make the call
	retried  bool
}

// words is what an HTTP API of AWS's says when it answers by itself, as {"message": "..."}
// and nothing else. A function that answers with exactly the same cannot be told from it.
var words = map[int]string{
	http.StatusUnauthorized:    "Unauthorized",
	http.StatusForbidden:       "Forbidden",
	http.StatusNotFound:        "Not Found",
	http.StatusTooManyRequests: "Too Many Requests",
}

// fromAWS reports whether AWS answered with this status by itself, and never asked the
// function. An answer to HEAD has no body, so its status has to do.
func (r *Reply) fromAWS(status int) bool {
	if r.Status != status || words[status] == "" {
		return false
	}
	if r.head {
		return status != http.StatusNotFound // a function's own is likelier
	}
	var body map[string]any
	return json.Unmarshal(r.Body, &body) == nil && len(body) == 1 && body["message"] == words[status]
}

// refused reports whether AWS refused the request by itself. For a call that takes a login
// token it says Unauthorized if there is none that it takes, and Forbidden if the token lacks
// the scope. An open call that is not open yet can get either. For any other, only Forbidden is
// AWS's.
func (r *Reply) refused() bool {
	return r.fromAWS(http.StatusForbidden) || (r.login || r.open) && r.fromAWS(http.StatusUnauthorized)
}

// Answered fails the test unless the request got past AWS, and the function did not fail. Any
// other answer of the function's passes: a 404 of its own, or the 501 of a call that is not
// written yet. The messages do not show the answer's body, as anyone may be able to read
// the pipeline's log.
func (r *Reply) Answered() {
	r.t.Helper()
	switch {
	case r.refused() && r.open:
		r.t.Fatalf("%s: AWS refused the request, though anyone may make the call: the API may not be deployed as the code here is", r.call)
	case r.fromAWS(http.StatusTooManyRequests) && r.open:
		r.t.Fatalf("%s: AWS refused the request, as the call gets more than the limit of its own that an open call has", r.call)
	case r.refused() && r.login && r.unsigned:
		r.t.Fatalf("%s: AWS refused the request, as it has no login token", r.call)
	case r.refused() && r.login && r.Status == http.StatusForbidden:
		r.t.Fatalf("%s: AWS refused the request, as the test login does not have the call's scope", r.call)
	case r.refused() && r.login:
		r.t.Fatalf("%s: AWS does not take the token of the test login: the API may not be deployed as the user pool is", r.call)
	case r.fromAWS(http.StatusForbidden) && r.unsigned:
		r.t.Fatalf("%s: AWS refused the request, as it is not signed", r.call)
	case r.fromAWS(http.StatusForbidden) && r.retried:
		r.t.Fatalf("%s: AWS still refuses the request, though it was sent again for a while: the role or person that runs this may not make the call", r.call)
	case r.fromAWS(http.StatusForbidden):
		r.t.Fatalf("%s: AWS refused the request: the role or person that runs this may not make the call", r.call)
	case r.fromAWS(http.StatusNotFound):
		r.t.Fatalf("%s: the API has no such call: it may not be deployed as the code here is", r.call)
	case r.fromAWS(http.StatusTooManyRequests):
		r.t.Fatalf("%s: AWS refused the request, as the API gets more than its requests_per_second or burst", r.call)
	case r.Status >= http.StatusInternalServerError && r.Status != http.StatusNotImplemented:
		r.t.Fatalf("%s: the status is %d, so the function failed or took too long: see its log", r.call, r.Status)
	}
}

// Refused fails the test unless AWS refused the request by itself, so that the function never
// got it.
func (r *Reply) Refused() {
	r.t.Helper()
	if !r.refused() {
		r.t.Fatalf("%s: the status is %d, and AWS should have refused the request before the function got it", r.call, r.Status)
	}
}

// JSON reads the answer's body into a value, and fails the test if it does not fit.
func (r *Reply) JSON(into any) {
	r.t.Helper()
	if err := json.Unmarshal(r.Body, into); err != nil {
		r.t.Fatalf("%s: the status is %d, and the body cannot be read as JSON: %v", r.call, r.Status, err)
	}
}
