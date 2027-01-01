package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/quota"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/search"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// Search answers POST /v1/accounts/{acct}/search. It has the same answer for an account that isn't the caller's as for one
// that isn't there. What somebody looks for is as private as their mail, so it is in no log and no error.
func (h *Handler) Search(ctx context.Context, request api.SearchRequest, caller limits.Limits) (api.SearchReply, error) {
	text := strings.TrimSpace(request.Body.Text)
	if text == "" {
		return api.Search400{Body: invalid([]api.ErrorField{{In: api.ErrorFieldInBody, Name: "/text"}})}, nil
	}
	own, err := caller.OneAccount(ctx, request.Acct)
	if errors.Is(err, limits.ErrRefused) {
		return api.Search404{Body: notFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	client := dynamodb.NewFromConfig(own)
	who := quota.Who{Account: request.Acct, Issuer: request.Caller.Issuer, Subject: request.Caller.Subject}
	wait, err := quota.Search.Use(ctx, client, h.table, who, time.Now())
	if err != nil {
		return nil, err
	}
	if wait > 0 {
		return api.Search429{RetryAfter: new(int32(wait / time.Second)), Body: rateLimited()}, nil //nolint:gosec // at most the seconds of an hour
	}
	index, err := caller.SearchIndex(ctx, request.Acct)
	if err != nil {
		return nil, err
	}
	settings, err := rows.ReadSettings(ctx, client, h.table, request.Acct)
	if err != nil {
		return nil, err
	}
	found, err := search.Search{
		Account: request.Acct, Table: h.table, Model: h.model, Rows: client,
		Models: bedrockruntime.NewFromConfig(index, func(o *bedrockruntime.Options) { o.Region = h.region }),
		Index: searchindex.Searcher{
			Client: s3vectors.NewFromConfig(index), Bucket: h.search, Account: request.Acct, Language: settings.Language,
		},
	}.Run(ctx, text)
	if err != nil {
		return nil, err
	}
	results := make([]api.SearchResult, len(found.Threads))
	for i, t := range found.Threads {
		var by []api.SearchResultFoundByItem
		if t.Words {
			by = append(by, api.SearchResultFoundByItemWords)
		}
		if t.Meaning {
			by = append(by, api.SearchResultFoundByItemMeaning)
		}
		results[i] = api.SearchResult{Thread: listed(t.Thread), Messages: t.Messages, FoundBy: by}
	}
	return api.Search200{
		CacheControl: api.Search200CacheControlNoStore, Body: api.SearchResults{Results: results, SearchedByMeaning: found.ByMeaning},
	}, nil
}
