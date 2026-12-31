package api

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/rules"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// ListRules answers GET /v1/accounts/{acct}/rules, with the account's rules and those that core runs after them. It has the
// same answer for an account that isn't the caller's as for one that isn't there.
func (h *Handler) ListRules(
	ctx context.Context, request api.ListRulesRequest, caller limits.Limits,
) (api.ListRulesReply, error) {
	config, err := caller.OneAccount(ctx, request.Acct)
	switch {
	case errors.Is(err, limits.ErrRefused):
		return api.ListRules404{Body: notFound()}, nil
	case err != nil:
		return nil, err
	}
	found, err := ownrules.Read(ctx, dynamodb.NewFromConfig(config), h.table, request.Acct)
	if err != nil {
		return nil, err
	}
	body := api.AccountRules{Lists: make([]api.RuleList, len(found))}
	for i, l := range found {
		body.Lists[i].When = api.RuleTrigger(l.When)
		if body.Lists[i].Rules, err = showRules(l.Rules); err != nil {
			return nil, err
		}
	}
	after := make([]ownrules.Rule, len(rules.After))
	for i, r := range rules.After {
		after[i] = ownrules.Of(r)
	}
	if body.AfterEverything, err = showRules(after); err != nil {
		return nil, err
	}
	return api.ListRules200{Body: body}, nil
}

// showRules gives rules as a client gets them.
func showRules(all []ownrules.Rule) ([]api.Rule, error) {
	shown := make([]api.Rule, len(all))
	for i, r := range all {
		var err error
		if shown[i], err = showRule(r); err != nil {
			return nil, err
		}
	}
	return shown, nil
}

// showRule gives a rule as it is stored, with enabled, which is always there, and with its problem, if it has one.
func showRule(r ownrules.Rule) (api.Rule, error) {
	var shown api.Rule
	data, err := json.Marshal(r)
	if err == nil {
		err = json.Unmarshal(data, &shown)
	}
	if err != nil {
		return api.Rule{}, errors.New("a rule can't be shown") // the cause could have a part of it
	}
	shown.Enabled = r.IsOn()
	if r.Problem != "" {
		shown.Problem = &r.Problem
	}
	return shown, nil
}
