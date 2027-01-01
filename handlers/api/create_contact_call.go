package api

import (
	"context"
	"net/http"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/contacts"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// CreateContact answers POST /v1/accounts/{acct}/contacts.
func (h *Handler) CreateContact(
	ctx context.Context, request api.CreateContactRequest, caller limits.Limits,
) (api.CreateContactReply, error) {
	changed, err := h.changeContacts(ctx, request.Acct, request.Caller, caller, func(c *contacts.Changer) (contacts.Contact, error) {
		wanted := contacts.Contact{Addresses: wantedAddresses(request.Body.Addresses), Labels: wantedLabels(request.Body.Labels)}
		if request.Body.Name != nil {
			wanted.Name = string(*request.Body.Name)
		}
		return c.Create(ctx, request.IdempotencyKey, wanted)
	})
	if err == nil {
		return api.CreateContact200{Body: changed}, nil
	}
	switch status, body := contactProblem(err); status {
	case http.StatusBadRequest:
		return api.CreateContact400{Body: body}, nil
	case http.StatusForbidden:
		return api.CreateContact403{Body: body}, nil
	case http.StatusNotFound:
		return api.CreateContact404{Body: body}, nil
	case http.StatusConflict:
		return api.CreateContact409{Body: body}, nil
	}
	return nil, err
}
