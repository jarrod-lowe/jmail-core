package ingest

import (
	"context"

	"github.com/jarrod-lowe/jmail-core/internal/addresses"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/ingest"
)

// ResolveAddresses answers POST /sys/v1/types/{type}/addresses:resolve, with the account that owns the first of
// the addresses that anybody owns. Any type may ask about any kind of address.
func (h *Handler) ResolveAddresses(ctx context.Context, request api.ResolveAddressesRequest) (api.ResolveAddressesReply, error) {
	candidates := make([]addresses.Address, len(request.Body.Addresses))
	for i, a := range request.Body.Addresses {
		candidates[i] = addresses.Address{Kind: a.Kind, Value: a.Value}
	}
	account, err := addresses.Owner(ctx, h.directory(), h.table, candidates)
	if err != nil {
		return nil, err
	}
	var owner api.Owner
	if account != "" {
		owner.Account = &account
	}
	return api.ResolveAddresses200{Body: owner}, nil
}
