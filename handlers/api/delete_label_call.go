package api

import (
	"context"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// DeleteLabel answers DELETE /v1/accounts/{acct}/labels/{label}.
func (h *Handler) DeleteLabel(
	ctx context.Context, request api.DeleteLabelRequest, caller limits.Limits,
) (api.DeleteLabelReply, error) {
	config, user, err := h.changing(ctx, request.Acct, request.Caller, caller)
	if err == nil {
		err = ownlabels.New(dynamodb.NewFromConfig(config), h.table, request.Acct, user.ID, h.listeners(config)).Delete(ctx, request.Label)
	}
	if err == nil {
		return api.DeleteLabel204{}, nil
	}
	switch status, body := labelProblem(err); status {
	case http.StatusForbidden:
		return api.DeleteLabel403{Body: body}, nil
	case http.StatusNotFound:
		return api.DeleteLabel404{Body: body}, nil
	case http.StatusConflict:
		return api.DeleteLabel409{Body: body}, nil
	}
	return nil, err
}
