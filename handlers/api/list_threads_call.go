package api

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
	"golang.org/x/sync/errgroup"
)

// ListThreads answers GET /v1/accounts/{acct}/threads, with a page of one list. It has the same answer for
// an account that isn't the caller's as for one that isn't there.
func (h *Handler) ListThreads(
	ctx context.Context, request api.ListThreadsRequest, caller limits.Limits,
) (api.ListThreadsReply, error) {
	own := ownlabels.IsID(request.List)
	if !own && !labels.Is(request.List) {
		return api.ListThreads400{Body: invalid([]api.ErrorField{{In: api.ErrorFieldInQuery, Name: "list"}})}, nil
	}
	config, err := caller.OneAccount(ctx, request.Acct)
	if errors.Is(err, limits.ErrRefused) {
		return api.ListThreads404{Body: notFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	client := dynamodb.NewFromConfig(config)
	var page lists.Page
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() (err error) {
		page, err = lists.Read(ctx, client, h.table, request.Acct, request.List, orEmpty(request.Before))
		return err
	})
	if own {
		group.Go(func() error {
			found, err := ownlabels.Find(ctx, client, h.table, request.Acct, request.List)
			if label, ok := found[request.List]; err == nil && (!ok || !label.Deleted.IsZero()) {
				err = ownlabels.ErrNone
			}
			return err
		})
	}
	switch err := group.Wait(); {
	case errors.Is(err, ownlabels.ErrNone):
		return api.ListThreads404{Body: notFound()}, nil
	case err != nil:
		return nil, err
	}
	return api.ListThreads200{Body: threadPage(page)}, nil
}

// nextPage is a cursor as a client gets it, or nothing if there is no next page.
func nextPage(cursor string) *api.Next {
	if cursor == "" {
		return nil
	}
	return new(api.Next(cursor))
}

func threadPage(page lists.Page) api.ThreadPage {
	threads := make([]api.ListedThread, len(page.Threads))
	for i, t := range page.Threads {
		threads[i] = listed(t)
	}
	return api.ThreadPage{Threads: threads, More: page.More, Next: nextPage(page.Next)}
}

func aboutOf(a *contract.About) *api.MessageAbout {
	if a == nil {
		return nil
	}
	return &api.MessageAbout{Key: a.Key, Name: a.Name, State: api.MessageAboutState(a.State), Says: unlessEmpty(a.Says), Link: unlessEmpty(a.Link)}
}

func listed(t lists.Thread) api.ListedThread {
	people := make([]api.Person, len(t.People))
	for i, p := range t.People {
		people[i] = api.Person{Kind: p.Kind, Value: p.Value, Name: unlessEmpty(p.Name)}
	}
	types := make([]api.TypeCount, 0, len(t.Types))
	for _, name := range slices.Sorted(maps.Keys(t.Types)) {
		types = append(types, api.TypeCount{Type: name, Count: t.Types[name]})
	}
	on := make([]api.ThreadLabel, len(t.Labels))
	for i, l := range t.Labels {
		on[i] = api.ThreadLabel{Id: l.ID, By: l.By, At: l.At, From: unlessEmpty(l.From)}
	}
	var timer *api.Timer
	if t.Timer != nil {
		timer = &api.Timer{Day: t.Timer.Day, Next: t.Timer.Next}
	}
	return api.ListedThread{
		Id: t.ID, Rev: t.Rev, Subject: t.Subject, People: people, Preview: t.Preview, Unread: t.Unread,
		SenderKind: api.SenderKind(t.SenderKind), About: aboutOf(t.About),
		LastAt: t.LastAt, Count: t.Count, Types: types, Place: t.Place, Labels: on, Arrived: t.Arrived, Timer: timer,
	}
}
