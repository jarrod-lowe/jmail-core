package api

import (
	"context"
	"net/http"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// RestoreLabel answers POST /v1/accounts/{acct}/labels:restore.
func (h *Handler) RestoreLabel(
	ctx context.Context, request api.RestoreLabelRequest, caller limits.Limits,
) (api.RestoreLabelReply, error) {
	name := ""
	if request.Body.Name != nil {
		name = string(*request.Body.Name)
	}
	label, err := h.changeLabel(ctx, request.Acct, request.Caller, caller, func(c *ownlabels.Changer) (ownlabels.Label, error) {
		return c.Restore(ctx, string(request.Body.Id), name)
	})
	if err == nil {
		return api.RestoreLabel200{Body: label}, nil
	}
	switch status, body := labelProblem(err); status {
	case http.StatusBadRequest:
		return api.RestoreLabel400{Body: body}, nil
	case http.StatusForbidden:
		return api.RestoreLabel403{Body: body}, nil
	case http.StatusNotFound:
		return api.RestoreLabel404{Body: body}, nil
	case http.StatusConflict:
		return api.RestoreLabel409{Body: body}, nil
	}
	return nil, err
}
