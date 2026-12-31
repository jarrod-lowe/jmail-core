package api

import (
	"context"
	"net/http"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// RenameLabel answers PATCH /v1/accounts/{acct}/labels/{label}.
func (h *Handler) RenameLabel(
	ctx context.Context, request api.RenameLabelRequest, caller limits.Limits,
) (api.RenameLabelReply, error) {
	label, err := h.changeLabel(ctx, request.Acct, request.Caller, caller, func(c *ownlabels.Changer) (ownlabels.Label, error) {
		return c.Rename(ctx, request.Label, string(request.Body.Name))
	})
	if err == nil {
		return api.RenameLabel200{Body: label}, nil
	}
	switch status, body := labelProblem(err); status {
	case http.StatusBadRequest:
		return api.RenameLabel400{Body: body}, nil
	case http.StatusForbidden:
		return api.RenameLabel403{Body: body}, nil
	case http.StatusNotFound:
		return api.RenameLabel404{Body: body}, nil
	case http.StatusConflict:
		return api.RenameLabel409{Body: body}, nil
	}
	return nil, err
}
