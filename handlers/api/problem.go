package api

import (
	"context"

	"github.com/jarrod-lowe/jmail-core/internal/problem"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

// The compiler checks this line against the calls in the API's document. If you add or
// change one there, this is where the error appears.
var _ api.Calls = (*Handler)(nil)

// Problem makes the answer to a request that no method answered, in core's own error shape.
func (h *Handler) Problem(_ context.Context, p httpapi.Problem) httpapi.ProblemReply {
	return problem.Reply(p)
}

// forbidden is the body for a caller who has no account.
func forbidden() api.Error {
	return api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindForbidden}}
}

// rateLimited is the body for a caller who has used a call as often as they may for now.
func rateLimited() api.RateLimited {
	return api.RateLimited{Error: &api.RateLimitedError{Kind: api.RateLimitedErrorKindRateLimited}}
}
