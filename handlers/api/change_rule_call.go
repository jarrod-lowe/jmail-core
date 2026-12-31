package api

import (
	"context"
	"net/http"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// ChangeRule answers PATCH /v1/accounts/{acct}/rules/{rule}.
func (h *Handler) ChangeRule(
	ctx context.Context, request api.ChangeRuleRequest, caller limits.Limits,
) (api.ChangeRuleReply, error) {
	rule, err := h.changeRules(ctx, request.Acct, request.Caller, caller, func(c *ownrules.Changer) (ownrules.Rule, error) {
		steps, err := wantedSteps(request.Body.Steps)
		if err != nil {
			return ownrules.Rule{}, err
		}
		with := ownrules.Change{
			Name: (*string)(request.Body.Name), Description: (*string)(request.Body.Description),
			Enabled: request.Body.Enabled, From: wantedSource(request.Body.From), Steps: steps,
		}
		if request.Body.Position != nil {
			with.Position = new(wantedPosition(*request.Body.Position))
		}
		return c.Change(ctx, request.Rule, with)
	})
	if err == nil {
		return api.ChangeRule200{Body: rule}, nil
	}
	switch status, body := ruleProblem(err); status {
	case http.StatusBadRequest:
		return api.ChangeRule400{Body: body}, nil
	case http.StatusForbidden:
		return api.ChangeRule403{Body: body}, nil
	case http.StatusNotFound:
		return api.ChangeRule404{Body: body}, nil
	case http.StatusConflict:
		return api.ChangeRule409{Body: body}, nil
	}
	return nil, err
}
