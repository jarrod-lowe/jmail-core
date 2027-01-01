package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/jarrod-lowe/jmail-core/contract"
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
	text, filter, wrong := wantedIn(request.Body)
	if wrong != nil {
		return api.Search400{Body: invalid(wrong)}, nil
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
	}.Run(ctx, text, filter)
	if err != nil {
		return nil, err
	}
	results := make([]api.SearchResult, len(found.Threads))
	for i, t := range found.Threads {
		by := make([]api.SearchResultFoundByItem, 0, 2)
		if t.Words {
			by = append(by, api.SearchResultFoundByItemWords)
		}
		if t.Meaning {
			by = append(by, api.SearchResultFoundByItemMeaning)
		}
		results[i] = api.SearchResult{Thread: listed(t.Thread), Messages: t.Messages, FoundBy: by}
	}
	body := api.SearchResults{Results: results, SearchedByMeaning: found.ByMeaning}
	if !found.BackTo.IsZero() {
		body.CompleteBackTo = new(found.BackTo.UTC())
	}
	return api.Search200{CacheControl: api.Search200CacheControlNoStore, Body: body}, nil
}

// wantedIn reads what somebody looks for, and gives what is wrong with it that the API's document can't say.
func wantedIn(body api.SearchQuery) (text string, filter searchindex.Filter, wrong []api.ErrorField) {
	is := func(name string) { wrong = append(wrong, api.ErrorField{In: api.ErrorFieldInBody, Name: name}) }
	if f := body.Filters; f != nil {
		for _, a := range f.From {
			filter.From = append(filter.From, contract.Address{Kind: a.Kind, Value: string(a.Value)})
		}
		if f.Since != nil {
			if filter.Since = f.Since.Truncate(time.Second); filter.Since.Unix() < 0 {
				is("/filters/since")
			}
		}
		if f.Before != nil {
			if filter.Before = f.Before.Truncate(time.Second); filter.Before.Unix() <= 0 || !filter.Before.After(filter.Since) {
				is("/filters/before")
			}
		}
	}
	if body.Text != nil {
		text = strings.TrimSpace(*body.Text)
	}
	if text == "" && (body.Text != nil || len(filter.From) == 0) {
		is("/text")
	}
	return text, filter, wrong
}
