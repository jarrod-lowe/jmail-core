package api

import (
	"context"
	"net/http"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/contacts"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// DeleteContact answers DELETE /v1/accounts/{acct}/contacts/{contact}.
func (h *Handler) DeleteContact(
	ctx context.Context, request api.DeleteContactRequest, caller limits.Limits,
) (api.DeleteContactReply, error) {
	changed, err := h.changeContacts(ctx, request.Acct, request.Caller, caller, func(c *contacts.Changer) (contacts.Contact, error) {
		return c.Delete(ctx, request.Contact)
	})
	if err == nil {
		return api.DeleteContact200{Body: changed}, nil
	}
	switch status, body := contactProblem(err); status {
	case http.StatusForbidden:
		return api.DeleteContact403{Body: body}, nil
	case http.StatusNotFound:
		return api.DeleteContact404{Body: body}, nil
	case http.StatusConflict:
		return api.DeleteContact409{Body: body}, nil
	}
	return nil, err
}
