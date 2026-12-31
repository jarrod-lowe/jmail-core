package api

import (
	"context"
	"net/http"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// CreateLabel answers POST /v1/accounts/{acct}/labels.
func (h *Handler) CreateLabel(
	ctx context.Context, request api.CreateLabelRequest, caller limits.Limits,
) (api.CreateLabelReply, error) {
	label, err := h.changeLabel(ctx, request.Acct, request.Caller, caller, func(c *ownlabels.Changer) (ownlabels.Label, error) {
		return c.Create(ctx, request.IdempotencyKey, string(request.Body.Name))
	})
	if err == nil {
		return api.CreateLabel200{Body: label}, nil
	}
	switch status, body := labelProblem(err); status {
	case http.StatusBadRequest:
		return api.CreateLabel400{Body: body}, nil
	case http.StatusForbidden:
		return api.CreateLabel403{Body: body}, nil
	case http.StatusNotFound:
		return api.CreateLabel404{Body: body}, nil
	case http.StatusConflict:
		return api.CreateLabel409{Body: body}, nil
	}
	return nil, err
}
