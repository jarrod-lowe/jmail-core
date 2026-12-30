package clients

import (
	"context"
	"errors"
	"strings"

	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/clients"
)

// GetClient answers GET /v1/clients/{name}. Anyone may make this call, so it answers only with what everybody may know.
//
// The API's address is the one that it was asked at. rdk can't tell a function the address of the API that it answers for.
func (h *Handler) GetClient(_ context.Context, request api.GetClientRequest) (api.GetClientReply, error) {
	if request.Host == nil {
		return nil, errors.New("the request has no Host, so the API's address isn't known")
	}
	login, ok := h.logins[request.Name]
	if !ok {
		return api.GetClient404{Body: api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindNotFound}}}, nil
	}
	return api.GetClient200{Body: api.ClientConnection{
		Client: request.Name, Api: "https://" + strings.ToLower(*request.Host), Login: login, Live: h.live,
	}}, nil
}
