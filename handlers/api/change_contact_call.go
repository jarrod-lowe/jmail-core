package api

import (
	"context"
	"net/http"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/contacts"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// ChangeContact answers PATCH /v1/accounts/{acct}/contacts/{contact}.
func (h *Handler) ChangeContact(
	ctx context.Context, request api.ChangeContactRequest, caller limits.Limits,
) (api.ChangeContactReply, error) {
	changed, err := h.changeContacts(ctx, request.Acct, request.Caller, caller, func(c *contacts.Changer) (contacts.Contact, error) {
		return c.Change(ctx, request.Contact, contacts.Change{
			Name: (*string)(request.Body.Name), Addresses: wantedAddresses(request.Body.Addresses), Labels: wantedLabels(request.Body.Labels),
		})
	})
	if err == nil {
		return api.ChangeContact200{Body: changed}, nil
	}
	switch status, body := contactProblem(err); status {
	case http.StatusBadRequest:
		return api.ChangeContact400{Body: body}, nil
	case http.StatusForbidden:
		return api.ChangeContact403{Body: body}, nil
	case http.StatusNotFound:
		return api.ChangeContact404{Body: body}, nil
	case http.StatusConflict:
		return api.ChangeContact409{Body: body}, nil
	}
	return nil, err
}
