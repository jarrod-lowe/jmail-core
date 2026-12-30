// Package problem makes the body of every error, for each function that answers calls. "Errors" in
// PROTOCOL.md describes it. It holds codes and data, and never sentences.
package problem

import (
	"net/http"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

type errorReply struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Kind   string       `json:"kind"`
	Fields []errorField `json:"fields,omitempty"`
}

// errorField is the place of a value that is wrong.
type errorField struct {
	In   string `json:"in"`   // path, query, header or body
	Name string `json:"name"` // of the parameter, or the place in the body, such as /labels/0
}

// Reply is the answer to a request that no method answered: one that is not what the API's document
// says, or one whose method returned an error. The status stays that of p.
func Reply(p httpapi.Problem) httpapi.ProblemReply {
	body := errorBody{Kind: Kind(p.Status)}
	for _, f := range p.Fields {
		body.Fields = append(body.Fields, errorField{In: f.In, Name: f.Name})
	}
	return httpapi.ProblemReply{ContentType: "application/json", Body: errorReply{body}}
}

// Kind is the kind of error that goes with a status.
func Kind(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalidRequest"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "notFound"
	case http.StatusConflict:
		return "conflict"
	default:
		return "serverFail"
	}
}
