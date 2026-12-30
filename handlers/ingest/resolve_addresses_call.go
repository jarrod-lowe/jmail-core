package ingest

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/addresses"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/ingest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/ingest/limits"
)

// ResolveAddresses answers POST /sys/v1/types/{type}/addresses:resolve, with the account that owns the first of
// the addresses that anybody owns. Any type may ask about any kind of address.
func (h *Handler) ResolveAddresses(
	ctx context.Context, request api.ResolveAddressesRequest, caller limits.Limits,
) (api.ResolveAddressesReply, error) {
	config, err := caller.Directory(ctx)
	if err != nil {
		return nil, err
	}
	candidates := make([]addresses.Address, len(request.Body.Addresses))
	for i, a := range request.Body.Addresses {
		candidates[i] = addresses.Address{Kind: a.Kind, Value: string(a.Value)}
	}
	account, err := addresses.Owner(ctx, dynamodb.NewFromConfig(config), h.table, candidates)
	if err != nil {
		return nil, err
	}
	var owner api.Owner
	if account != "" {
		owner.Account = &account
	}
	return api.ResolveAddresses200{Body: owner}, nil
}
