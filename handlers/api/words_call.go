package api

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/registry"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/words"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// Words answers GET /v1/words, with every phrase in one language. It is the same for every caller, and somebody with no
// account gets it too.
func (h *Handler) Words(
	ctx context.Context, request api.WordsRequest, caller limits.Limits,
) (api.WordsReply, error) {
	manifests, err := h.manifests(ctx, caller)
	if err != nil {
		return nil, err
	}
	all := h.words(manifests)
	version, err := all.Version()
	if err != nil {
		return nil, err
	}
	types := make(map[string]api.TypeWords, len(all.Types))
	for name, phrases := range all.Types {
		types[name] = inLanguage(phrases, request.Lang)
	}
	return api.Words200{Body: api.Words{
		Lang: request.Lang, Version: api.WordsStamp(version), Core: inLanguage(h.core, request.Lang), Types: types,
	}}, nil
}

func inLanguage(phrases words.Phrases, language string) map[string]api.ClientPhrase {
	found := map[string]api.ClientPhrase{}
	for name, text := range words.In(phrases, language) {
		found[name] = api.ClientPhrase(text)
	}
	return found
}

// words are core's and those of the types.
func (h *Handler) words(manifests []contract.Manifest) words.All {
	all := words.All{Core: h.core, Types: make(map[string]words.Phrases, len(manifests))}
	for _, m := range manifests {
		all.Types[m.Type] = m.Words
	}
	return all
}

// manifests reads what the types registered with. It keeps no copy, so what a type registers counts from the next call.
func (h *Handler) manifests(ctx context.Context, caller limits.Limits) ([]contract.Manifest, error) {
	config, err := caller.Manifests(ctx)
	if err != nil {
		return nil, err
	}
	return registry.ReadAll(ctx, dynamodb.NewFromConfig(config), h.table)
}
