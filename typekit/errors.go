package typekit

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Call is a step that can fail.
type Call string

// The steps. CallCheck is the check of a message before anything is sent. That of a manifest is a part of CallRegister.
const (
	CallCheck    Call = "check"
	CallRegister Call = "manifest"
	CallResolve  Call = "addresses:resolve"
	CallPrepare  Call = "messages:prepare"
	CallUpload   Call = "upload"
	CallCommit   Call = "messages:commit"
)

// Kind is core's name for what went wrong.
type Kind string

// The kinds of error.
const (
	KindInvalidRequest Kind = "invalidRequest"
	KindForbidden      Kind = "forbidden"
	KindNotFound       Kind = "notFound" // there is no such account
	KindConflict       Kind = "conflict"
	KindServerFail     Kind = "serverFail"
)

// Error is why a call failed. Its text never holds an address, an account, a link or anything else of a message, so it
// can be logged.
type Error struct {
	Call   Call
	Status int     // the HTTP status, or 0 if there was no answer
	Kind   Kind    // empty if it wasn't core that answered, but AWS itself
	Fields []Field // what is wrong with the request, if core says

	what  string // for the text, if there is no status
	cause error  // only one whose text is safe too
	lost  bool   // the connection broke before the answer
}

// Field is the place of a value that is wrong.
type Field struct {
	In   string `json:"in"`   // path, query, header or body
	Name string `json:"name"` // of the parameter, or the place in the body, such as /files/0/id
}

func (e *Error) Error() string {
	var text strings.Builder
	fmt.Fprintf(&text, "typekit: %s: ", e.Call)
	switch {
	case e.Status == 0:
		text.WriteString(e.what)
	case e.Kind != "":
		fmt.Fprintf(&text, "core answered %d, %s", e.Status, e.Kind)
	case e.Call == CallUpload:
		fmt.Fprintf(&text, "S3 answered %d", e.Status)
	default:
		fmt.Fprintf(&text, "AWS answered %d, and core didn't get the request, or failed", e.Status)
	}
	for i, f := range e.Fields {
		sep := ", "
		if i == 0 {
			sep = ": wrong at "
		}
		fmt.Fprintf(&text, "%s%s %s", sep, f.In, f.Name)
	}
	if e.cause != nil {
		fmt.Fprintf(&text, ": %v", e.cause)
	}
	return text.String()
}

// Unwrap gives a *contract.Error if the message or the manifest breaks the contract, or the context's error if that ended
// the call.
func (e *Error) Unwrap() error { return e.cause }

// HTTPStatusCode is for the AWS SDK's retryer.
func (e *Error) HTTPStatusCode() int { return e.Status }

// ConnectionError is for the AWS SDK's retryer.
func (e *Error) ConnectionError() bool { return e.lost }

// Hopeless says that trying again later can't help, so a type sets the message aside at once: it isn't as the contract
// says, or there is no such account. Any other error may pass, such as when core is down, a role lacks permission, or the
// type isn't registered. No error of a manifest is hopeless, as there is nothing wrong with the message, and the type's
// next release can put it right.
func Hopeless(err error) bool {
	e, ok := errors.AsType[*Error](err)
	if !ok || e.Call == CallRegister {
		return false
	}
	switch e.Status {
	case 0:
		return e.Call == CallCheck
	case http.StatusBadRequest, http.StatusNotFound:
		// AWS's own 404 says that core has no such call, as before a deploy.
		return e.Kind == KindInvalidRequest || e.Kind == KindNotFound
	case http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
		return e.Call != CallUpload
	}
	return false
}

// unregistered says whether core refused a message because its type isn't registered.
func unregistered(err error) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && e.Status == http.StatusConflict && slices.Contains(e.Fields, Field{In: "path", Name: "type"})
}

func invalid(what string, cause error) *Error {
	return &Error{Call: CallCheck, what: what + " isn't as it should be", cause: cause}
}
