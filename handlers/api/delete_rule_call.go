package api

import (
	"context"
	"net/http"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// DeleteRule answers DELETE /v1/accounts/{acct}/rules/{rule}.
func (h *Handler) DeleteRule(
	ctx context.Context, request api.DeleteRuleRequest, caller limits.Limits,
) (api.DeleteRuleReply, error) {
	rule, err := h.changeRules(ctx, request.Acct, request.Caller, caller, func(c *ownrules.Changer) (ownrules.Rule, error) {
		return c.Delete(ctx, request.Rule)
	})
	if err == nil {
		return api.DeleteRule200{Body: rule}, nil
	}
	switch status, body := ruleProblem(err); status {
	case http.StatusForbidden:
		return api.DeleteRule403{Body: body}, nil
	case http.StatusNotFound:
		return api.DeleteRule404{Body: body}, nil
	case http.StatusConflict:
		return api.DeleteRule409{Body: body}, nil
	}
	return nil, err
}
