package api

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
	"golang.org/x/sync/errgroup"
)

// Startup answers GET /v1/startup, with the caller's accounts. rdk has read which those are, and each is
// read with credentials for that account alone. The reads are side by side, as a client waits for this.
func (h *Handler) Startup(
	ctx context.Context, _ api.StartupRequest, caller limits.Limits,
) (api.StartupReply, error) {
	ids := caller.Accounts()
	if len(ids) == 0 {
		return api.Startup403{Body: forbidden()}, nil
	}
	accounts := make([]api.Account, len(ids))
	group, ctx := errgroup.WithContext(ctx)
	for i, id := range ids {
		group.Go(func() error {
			var err error
			accounts[i], err = h.account(ctx, id, caller)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return api.Startup200{Body: api.Startup{Accounts: accounts}}, nil
}

func (h *Handler) account(ctx context.Context, id string, caller limits.Limits) (api.Account, error) {
	config, err := caller.OneAccount(ctx, id)
	if err != nil {
		return api.Account{}, err
	}
	client := dynamodb.NewFromConfig(config)
	var settings rows.Settings
	var totals lists.Totals
	var inbox lists.Page
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() (err error) {
		settings, err = rows.ReadSettings(ctx, client, h.table, id)
		return err
	})
	group.Go(func() (err error) {
		totals, err = lists.Sum(ctx, client, h.table, id, lists.Inbox)
		return err
	})
	group.Go(func() (err error) {
		inbox, err = lists.Newest(ctx, client, h.table, id, lists.Inbox)
		return err
	})
	if err := group.Wait(); err != nil {
		return api.Account{}, err
	}
	return api.Account{
		Id: id, Language: settings.Language, Inbox: threadPage(inbox),
		Totals: api.PlaceTotals{Inbox: api.Totals{Total: totals.Total, Unread: totals.Unread}},
	}, nil
}
