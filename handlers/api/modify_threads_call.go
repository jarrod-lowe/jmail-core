package api

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modify"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
	"golang.org/x/sync/errgroup"
)

// ModifyThreads answers POST /v1/accounts/{acct}/threads:modify, with each thread as it is after the change. It has the
// same answer for an account that isn't the caller's as for one that isn't there.
func (h *Handler) ModifyThreads(
	ctx context.Context, request api.ModifyThreadsRequest, caller limits.Limits,
) (api.ModifyThreadsReply, error) {
	changes, wrong := changesIn(request.Body.Threads)
	if len(wrong) > 0 {
		return api.ModifyThreads400{Body: api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindInvalidRequest, Fields: wrong}}}, nil
	}
	var config aws.Config
	var user users.User // for the log. It takes other credentials, so both are got side by side
	group, groupCtx := errgroup.WithContext(ctx)
	group.Go(func() (err error) {
		config, err = caller.OneAccount(groupCtx, request.Acct)
		return err
	})
	group.Go(func() (err error) {
		user, err = h.user(groupCtx, request.Caller, caller)
		return err
	})
	switch err := group.Wait(); {
	case errors.Is(err, limits.ErrRefused):
		return api.ModifyThreads404{Body: notFound()}, nil
	case errors.Is(err, users.ErrNobody):
		return api.ModifyThreads403{Body: forbidden()}, nil
	case err != nil:
		return nil, err
	}

	threads, err := modify.New(dynamodb.NewFromConfig(config), h.table, request.Acct, user.ID).
		Do(ctx, request.IdempotencyKey, changes)
	switch {
	case errors.Is(err, modify.ErrKeyUsed):
		return api.ModifyThreads409{Body: conflict(api.ErrorField{In: api.ErrorFieldInHeader, Name: "Idempotency-Key"})}, nil
	case errors.Is(err, commit.ErrConflict):
		return api.ModifyThreads409{Body: conflict()}, nil
	case err != nil:
		return nil, err
	}
	reply := api.ModifiedThreads{Threads: make([]api.ModifiedThread, len(threads))}
	for i, t := range threads {
		reply.Threads[i].Id = changes[i].Thread
		if t == nil {
			reply.Threads[i].Problem = new(api.ModifiedThreadProblemNotFound)
			continue
		}
		reply.Threads[i].Thread = new(listed(*t))
	}
	return api.ModifyThreads200{CacheControl: api.ModifyThreads200CacheControlNoStore, Body: reply}, nil
}

// changesIn are the changes that a request asks for, and what is wrong with it that the API's document can't say.
func changesIn(threads []api.ThreadChange) (changes []modify.Change, wrong []api.ErrorField) {
	had := map[string]bool{}
	for i, t := range threads {
		change := modify.Change{Thread: t.Id, Read: t.Read}
		if t.Seen != nil {
			change.Seen = *t.Seen
		} else if t.Read {
			wrong = append(wrong, api.ErrorField{In: api.ErrorFieldInBody, Name: fmt.Sprintf("/threads/%d/seen", i)})
		}
		if had[t.Id] {
			wrong = append(wrong, api.ErrorField{In: api.ErrorFieldInBody, Name: fmt.Sprintf("/threads/%d/id", i)})
		}
		had[t.Id] = true
		changes = append(changes, change)
	}
	return changes, wrong
}

func conflict(fields ...api.ErrorField) api.Error {
	return api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindConflict, Fields: fields}}
}
