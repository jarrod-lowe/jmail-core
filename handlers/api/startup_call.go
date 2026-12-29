package api

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// Startup answers GET /v1/startup, with the caller's accounts. rdk has read which those are, and each is
// read with credentials for that account alone.
func (h *Handler) Startup(
	ctx context.Context, _ api.StartupRequest, caller limits.Limits,
) (api.StartupReply, error) {
	ids := caller.Accounts()
	if len(ids) == 0 {
		return api.Startup403{Body: forbidden()}, nil
	}
	accounts := make([]api.Account, 0, len(ids))
	for _, id := range ids {
		config, err := caller.OneAccount(ctx, id)
		if err != nil {
			return nil, err
		}
		settings, err := rows.ReadSettings(ctx, dynamodb.NewFromConfig(config), h.table, id)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, api.Account{Id: id, Language: settings.Language})
	}
	return api.Startup200{Body: api.Startup{Accounts: accounts}}, nil
}
