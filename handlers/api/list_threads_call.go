package api

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// ListThreads answers GET /v1/accounts/{acct}/threads, with the newest threads of one list. It has the same answer for
// an account that isn't the caller's as for one that isn't there.
func (h *Handler) ListThreads(
	ctx context.Context, request api.ListThreadsRequest, caller limits.Limits,
) (api.ListThreadsReply, error) {
	config, err := caller.OneAccount(ctx, request.Acct)
	if errors.Is(err, limits.ErrRefused) {
		return api.ListThreads404{Body: api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindNotFound}}}, nil
	}
	if err != nil {
		return nil, err
	}
	page, err := lists.Newest(ctx, dynamodb.NewFromConfig(config), h.table, request.Acct, string(request.List))
	if err != nil {
		return nil, err
	}
	return api.ListThreads200{Body: threadPage(page)}, nil
}

func threadPage(page lists.Page) api.ThreadPage {
	threads := make([]api.ListedThread, len(page.Threads))
	for i, t := range page.Threads {
		people := make([]api.Person, len(t.People))
		for j, p := range t.People {
			people[j] = api.Person{Kind: p.Kind, Value: p.Value}
			if p.Name != "" {
				people[j].Name = &p.Name
			}
		}
		types := make([]api.TypeCount, 0, len(t.Types))
		for _, name := range slices.Sorted(maps.Keys(t.Types)) {
			types = append(types, api.TypeCount{Type: name, Count: t.Types[name]})
		}
		threads[i] = api.ListedThread{
			Id: t.ID, Rev: t.Rev, Subject: t.Subject, People: people, Preview: t.Preview, Unread: t.Unread,
			LastAt: t.LastAt, Count: t.Count, Types: types, Place: t.Place,
		}
	}
	return api.ThreadPage{Threads: threads, More: page.More}
}
