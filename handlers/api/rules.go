package api

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// saveRule is changeRules for a change that checks the rule, which takes what the types of message registered with.
func (h *Handler) saveRule(
	ctx context.Context, account string, login httpapi.Login, caller limits.Limits, change func(*ownrules.Changer) (ownrules.Rule, error),
) (api.Rule, error) {
	return h.changeRules(ctx, account, login, caller, func(c *ownrules.Changer) (_ ownrules.Rule, err error) {
		if c.Types, err = h.manifests(ctx, caller); err != nil {
			return ownrules.Rule{}, err
		}
		return change(c)
	})
}

// changeRules makes a change to the rules of the account, and gives the rule that it was about.
func (h *Handler) changeRules(
	ctx context.Context, account string, login httpapi.Login, caller limits.Limits, change func(*ownrules.Changer) (ownrules.Rule, error),
) (api.Rule, error) {
	config, user, err := h.changing(ctx, account, login, caller)
	if err != nil {
		return api.Rule{}, err
	}
	r, err := change(ownrules.NewChanger(dynamodb.NewFromConfig(config), h.table, account, user.ID, h.listeners(config)))
	if err != nil {
		return api.Rule{}, err
	}
	return showRule(r)
}

// wantedSteps are the steps that a client sent, or nil if it sent none.
func wantedSteps(sent api.RuleSteps) ([]ownrules.Step, error) {
	if sent == nil {
		return nil, nil
	}
	var steps []ownrules.Step
	data, err := json.Marshal(sent)
	if err == nil {
		err = json.Unmarshal(data, &steps)
	}
	if err != nil {
		return nil, errors.New("the steps of a request can't be read") // the cause could have a part of them
	}
	return steps, nil
}

func wantedSource(sent *api.WantedRuleSource) *ownrules.From {
	if sent == nil {
		return nil
	}
	return &ownrules.From{ID: string(sent.Id), Rev: int(sent.Rev)}
}

func wantedPosition(sent api.RulePosition) ownrules.Position {
	var to ownrules.Position
	switch {
	case sent.Before != nil:
		to.Before = string(*sent.Before)
	case sent.After != nil:
		to.After = string(*sent.After)
	case sent.At != nil:
		to.At = string(*sent.At)
	}
	return to
}

// ruleProblem is the answer to a change of a rule that failed for a reason that the client can do something about. For any
// other the status is 0.
func ruleProblem(err error) (status int, body api.Error) {
	if refused, ok := errors.AsType[*ownrules.Refused](err); ok {
		fields := make([]api.ErrorField, len(refused.Mistakes))
		for i, m := range refused.Mistakes {
			fields[i] = api.ErrorField{In: api.ErrorFieldInBody, Name: m.At, Why: &m.Why}
		}
		return http.StatusBadRequest, invalid(fields)
	}
	switch {
	case errors.Is(err, ownrules.ErrNone):
		return http.StatusNotFound, notFound()
	case errors.Is(err, ownrules.ErrTaken):
		return http.StatusConflict, conflict(api.ErrorField{In: api.ErrorFieldInBody, Name: "/id", Why: new("taken")})
	case errors.Is(err, ownrules.ErrTooMany):
		return http.StatusConflict, api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindOverQuota}}
	}
	return labelProblem(err) // the others are the same for both
}
