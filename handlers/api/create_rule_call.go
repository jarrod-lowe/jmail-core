package api

import (
	"context"
	"net/http"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// CreateRule answers POST /v1/accounts/{acct}/rules.
func (h *Handler) CreateRule(
	ctx context.Context, request api.CreateRuleRequest, caller limits.Limits,
) (api.CreateRuleReply, error) {
	rule, err := h.changeRules(ctx, request.Acct, request.Caller, caller, func(c *ownrules.Changer) (ownrules.Rule, error) {
		steps, err := wantedSteps(request.Body.Steps)
		if err != nil {
			return ownrules.Rule{}, err
		}
		wanted := ownrules.Rule{
			ID: string(request.Body.Id), When: string(request.Body.When), Name: string(request.Body.Name),
			Enabled: request.Body.Enabled, From: wantedSource(request.Body.From), Steps: steps,
		}
		if request.Body.Description != nil {
			wanted.Description = string(*request.Body.Description)
		}
		return c.Create(ctx, request.IdempotencyKey, wanted, wantedPosition(request.Body.Position))
	})
	if err == nil {
		return api.CreateRule200{Body: rule}, nil
	}
	switch status, body := ruleProblem(err); status {
	case http.StatusBadRequest:
		return api.CreateRule400{Body: body}, nil
	case http.StatusForbidden:
		return api.CreateRule403{Body: body}, nil
	case http.StatusNotFound:
		return api.CreateRule404{Body: body}, nil
	case http.StatusConflict:
		return api.CreateRule409{Body: body}, nil
	}
	return nil, err
}
