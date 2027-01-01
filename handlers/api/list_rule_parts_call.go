package api

import (
	"context"
	"strings"

	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// ListRuleParts answers GET /v1/rule-parts, with what a rule can be made of. It is the same for every caller, and somebody with
// no account gets it too.
func (h *Handler) ListRuleParts(
	ctx context.Context, request api.ListRulePartsRequest, caller limits.Limits,
) (api.ListRulePartsReply, error) {
	manifests, err := h.manifests(ctx, caller)
	if err != nil {
		return nil, err
	}
	version, err := h.rulePartsVersion(manifests)
	if err != nil {
		return nil, err
	}
	tag := `"` + string(version) + `"`
	if request.IfNoneMatch != nil && matches(*request.IfNoneMatch, tag) {
		return api.ListRuleParts304{ETag: tag, CacheControl: api.ListRuleParts304CacheControlPrivateNoCache}, nil
	}
	parts, err := h.ruleParts(request.Lang, manifests)
	if err != nil {
		return nil, err
	}
	parts.Lang, parts.Version = request.Lang, version
	return api.ListRuleParts200{ETag: tag, CacheControl: api.ListRuleParts200CacheControlPrivateNoCache, Body: parts}, nil
}

// matches says whether an If-None-Match has this ETag, as RFC 9110 compares them: it is a list, or * for any, and a tag that
// something on the way has made weak is still the same. No tag of ours has a comma.
func matches(header, tag string) bool {
	for one := range strings.SplitSeq(header, ",") {
		if one = strings.TrimSpace(one); one == "*" || strings.TrimPrefix(one, "W/") == tag {
			return true
		}
	}
	return false
}
