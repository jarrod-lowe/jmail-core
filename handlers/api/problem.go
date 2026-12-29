package api

import (
	"context"
	"net/http"

	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

// The compiler checks this line against the calls in the API's document. If you add or
// change one there, this is where the error appears.
var _ api.Calls = (*Handler)(nil)

// errorReply is the body of every error, as "Errors" in PROTOCOL.md describes it. It holds
// codes and data, and never sentences.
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

// Problem makes the answer to a request that no method answered: one that is not what the
// API's document says, or one whose method returned an error. The status stays that of p.
func (h *Handler) Problem(_ context.Context, p httpapi.Problem) httpapi.ProblemReply {
	body := errorBody{Kind: kindOf(p.Status)}
	for _, f := range p.Fields {
		body.Fields = append(body.Fields, errorField{In: f.In, Name: f.Name})
	}
	return httpapi.ProblemReply{ContentType: "application/json", Body: errorReply{body}}
}

func kindOf(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalidRequest"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "notFound"
	default:
		return "serverFail"
	}
}
