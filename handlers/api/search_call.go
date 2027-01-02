package api

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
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
	text, filter, threads, wrong := wantedIn(request.Body)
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
	if there, err := h.hasLabels(ctx, client, request); err != nil {
		return nil, err
	} else if !there {
		return api.Search404{Body: notFound()}, nil
	}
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
		Models:      bedrockruntime.NewFromConfig(index, func(o *bedrockruntime.Options) { o.Region = h.region }),
		RerankModel: h.rerank, Reranker: bedrockruntime.NewFromConfig(index, func(o *bedrockruntime.Options) { o.Region = h.oregon }),
		Index: searchindex.Searcher{
			Client: s3vectors.NewFromConfig(index), Bucket: h.search, Account: request.Acct, Language: settings.Language,
		},
	}.Run(ctx, text, filter, threads)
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
	body := api.SearchResults{Results: results, SearchedByMeaning: found.ByMeaning, Reranked: found.Reranked}
	if !found.BackTo.IsZero() {
		body.CompleteBackTo = new(found.BackTo.UTC())
	}
	if found.Incomplete {
		body.Incomplete = new(true)
	}
	return api.Search200{CacheControl: api.Search200CacheControlNoStore, Body: body}, nil
}

// hasLabels says whether the account has all the labels that a search names, and none of them is deleted.
func (h *Handler) hasLabels(ctx context.Context, client *dynamodb.Client, request api.SearchRequest) (bool, error) {
	if request.Body.Filters == nil || len(request.Body.Filters.Labels) == 0 {
		return true, nil
	}
	ids := idsOf(request.Body.Filters.Labels)
	found, err := ownlabels.Find(ctx, client, h.table, request.Acct, ids...)
	return !slices.ContainsFunc(ids, func(id string) bool {
		label, ok := found[id]
		return !ok || !label.Deleted.IsZero()
	}), err
}

// idsOf gives each label once.
func idsOf(given []api.LabelId) []string {
	ids := make([]string, len(given))
	for i, id := range given {
		ids[i] = string(id)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// wantedIn reads what somebody looks for, and gives what is wrong with it that the API's document can't say.
func wantedIn(body api.SearchQuery) (text string, filter searchindex.Filter, threads search.Wanted, wrong []api.ErrorField) {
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
		for i, place := range f.Places {
			if !labels.IsPlace(place) {
				is("/filters/places/" + strconv.Itoa(i))
			}
		}
		threads = search.Wanted{Places: slices.Compact(slices.Sorted(slices.Values(f.Places))), Labels: idsOf(f.Labels), Unread: f.Unread != nil}
		if f.Flagged != nil {
			threads.Labels = append(threads.Labels, labels.Flagged)
		}
	}
	if body.Text != nil {
		text = strings.TrimSpace(*body.Text)
	}
	if text == "" && (body.Text != nil || len(filter.From) == 0) {
		is("/text")
	}
	return text, filter, threads, wrong
}
