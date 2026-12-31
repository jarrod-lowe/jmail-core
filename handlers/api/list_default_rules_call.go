package api

import (
	"context"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// ListDefaultRules answers GET /v1/default-rules, with the rules that a new account starts with. It is the same for every
// caller, and somebody with no account gets it too.
func (h *Handler) ListDefaultRules(
	_ context.Context, _ api.ListDefaultRulesRequest, _ limits.Limits,
) (api.ListDefaultRulesReply, error) {
	version, err := ownrules.StartingVersion()
	if err != nil {
		return nil, err
	}
	found := ownrules.StartingLists()
	body := api.DefaultRules{Version: api.DefaultRulesStamp(version), Lists: make([]api.DefaultRuleList, len(found))}
	for i, l := range found {
		shown, err := showRules(l.Rules)
		if err != nil {
			return nil, err
		}
		list := make([]api.DefaultRule, len(shown))
		for j, r := range shown {
			list[j] = api.DefaultRule{Id: r.Id, Rev: r.From.Rev, When: r.When, Name: r.Name, Description: r.Description, Steps: r.Steps}
		}
		body.Lists[i] = api.DefaultRuleList{When: api.RuleTrigger(l.When), Rules: list}
	}
	return api.ListDefaultRules200{Body: body}, nil
}
