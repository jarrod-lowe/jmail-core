package api

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/contacts"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// ListContacts answers GET /v1/accounts/{acct}/contacts. It has the same answer for an account that isn't the caller's as for
// one that isn't there, and so do the other calls for contacts.
func (h *Handler) ListContacts(
	ctx context.Context, request api.ListContactsRequest, caller limits.Limits,
) (api.ListContactsReply, error) {
	config, err := caller.OneAccount(ctx, request.Acct)
	switch {
	case errors.Is(err, limits.ErrRefused):
		return api.ListContacts404{Body: notFound()}, nil
	case err != nil:
		return nil, err
	}
	found, err := contacts.Read(ctx, dynamodb.NewFromConfig(config), h.table, request.Acct)
	if err != nil {
		return nil, err
	}
	list := make([]api.Contact, len(found))
	for i, c := range found {
		list[i] = showContact(c)
	}
	return api.ListContacts200{Body: api.ContactList{Contacts: list}}, nil
}
