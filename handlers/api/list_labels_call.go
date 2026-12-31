package api

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
	"golang.org/x/sync/errgroup"
)

// sumsAtOnce is how many labels' months are read at the same time. Each is a small query, and there can be 200.
const sumsAtOnce = 20

// ListLabels answers GET /v1/accounts/{acct}/labels, with how many threads each label is on. It has the same answer for an
// account that isn't the caller's as for one that isn't there, and so do the other calls for labels.
func (h *Handler) ListLabels(
	ctx context.Context, request api.ListLabelsRequest, caller limits.Limits,
) (api.ListLabelsReply, error) {
	config, err := caller.OneAccount(ctx, request.Acct)
	switch {
	case errors.Is(err, limits.ErrRefused):
		return api.ListLabels404{Body: notFound()}, nil
	case err != nil:
		return nil, err
	}
	client := dynamodb.NewFromConfig(config)
	found, err := ownlabels.Read(ctx, client, h.table, request.Acct)
	if err != nil {
		return nil, err
	}
	list := make([]api.Label, len(found))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(sumsAtOnce)
	for i, l := range found {
		group.Go(func() (err error) {
			list[i], err = h.counted(ctx, client, request.Acct, l)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return api.ListLabels200{Body: api.LabelList{Labels: list}}, nil
}
