package api

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/contacts"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// FindContact answers POST /v1/accounts/{acct}/contacts:find.
func (h *Handler) FindContact(
	ctx context.Context, request api.FindContactRequest, caller limits.Limits,
) (api.FindContactReply, error) {
	config, err := caller.OneAccount(ctx, request.Acct)
	switch {
	case errors.Is(err, limits.ErrRefused):
		return api.FindContact404{Body: notFound()}, nil
	case err != nil:
		return nil, err
	}
	address := contract.Address{Kind: string(request.Body.Address.Kind), Value: request.Body.Address.Value}
	found, err := contacts.Of(ctx, dynamodb.NewFromConfig(config), h.table, request.Acct, address)
	switch {
	case errors.Is(err, contacts.ErrAddress):
		return api.FindContact400{Body: invalid([]api.ErrorField{{In: api.ErrorFieldInBody, Name: "/address", Why: new("malformed")}})}, nil
	case err != nil:
		return nil, err
	case found == nil:
		return api.FindContact200{}, nil
	}
	return api.FindContact200{Body: api.FoundContact{Contact: new(showContact(*found))}}, nil
}
