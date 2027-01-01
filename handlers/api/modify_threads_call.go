package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modify"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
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
		return api.ModifyThreads400{Body: invalid(wrong)}, nil
	}
	config, user, err := h.changing(ctx, request.Acct, request.Caller, caller)
	switch {
	case errors.Is(err, limits.ErrRefused):
		return api.ModifyThreads404{Body: notFound()}, nil
	case errors.Is(err, users.ErrNobody):
		return api.ModifyThreads403{Body: forbidden()}, nil
	case err != nil:
		return nil, err
	}

	results, err := modify.New(dynamodb.NewFromConfig(config), h.table, request.Acct, user.ID, h.listeners(config)).
		Do(ctx, request.IdempotencyKey, changes)
	var noLabel *modify.LabelError
	switch {
	case errors.As(err, &noLabel):
		return api.ModifyThreads400{Body: invalid(wrongLabels(noLabel))}, nil
	case errors.Is(err, repeats.ErrKeyUsed):
		return api.ModifyThreads409{Body: conflict(api.ErrorField{In: api.ErrorFieldInHeader, Name: "Idempotency-Key"})}, nil
	case errors.Is(err, commit.ErrConflict), errors.Is(err, modify.ErrUnfinished):
		return api.ModifyThreads409{Body: conflict()}, nil
	case err != nil:
		return nil, err
	}
	reply := api.ModifiedThreads{Threads: make([]api.ModifiedThread, len(results))}
	for i, r := range results {
		reply.Threads[i].Id = changes[i].Thread
		switch {
		case r.Thread == nil:
			reply.Threads[i].Problem = new(api.ModifiedThreadProblemNotFound)
			continue
		case r.Conflict:
			reply.Threads[i].Problem = new(api.ModifiedThreadProblemConflict)
		case r.TooManyLabels:
			reply.Threads[i].Problem = new(api.ModifiedThreadProblemTooManyLabels)
		}
		reply.Threads[i].Thread = new(listed(*r.Thread))
	}
	return api.ModifyThreads200{CacheControl: api.ModifyThreads200CacheControlNoStore, Body: reply}, nil
}

// changing is what a call that changes an account needs: the account's credentials, and who asks, for the log. That takes
// other credentials, so it gets both side by side. It fails with limits.ErrRefused if the account isn't the caller's, and
// with users.ErrNobody if the login belongs to no user.
func (h *Handler) changing(
	ctx context.Context, account string, login httpapi.Login, caller limits.Limits,
) (config aws.Config, user users.User, err error) {
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() (err error) {
		config, err = caller.OneAccount(ctx, account)
		return err
	})
	group.Go(func() (err error) {
		user, err = h.user(ctx, login, caller)
		return err
	})
	err = group.Wait()
	return config, user, err
}

// changesIn are the changes that a request asks for, and what is wrong with it that the API's document can't say.
func changesIn(threads []api.ThreadChange) (changes []modify.Change, wrong []api.ErrorField) {
	had := map[string]bool{}
	for i, t := range threads {
		is := func(name string) {
			wrong = append(wrong, api.ErrorField{In: api.ErrorFieldInBody, Name: fmt.Sprintf("/threads/%d%s", i, name)})
		}
		change := modify.Change{Thread: t.Id, Read: t.Read}
		change.PutOn, change.TakeOff = labelsIn(t.PutOn), labelsIn(t.TakeOff)
		change.ClearTimer = t.ClearTimer != nil && *t.ClearTimer
		if t.Timer != nil {
			if change.Day = t.Timer.Day; !canBeDay(change.Day, time.Now()) {
				is("/timer/day")
			}
			if change.ClearTimer {
				is("/clearTimer")
			}
		}
		if t.Place == nil && t.Read == nil && change.PutOn == nil && change.TakeOff == nil && t.Timer == nil && !change.ClearTimer {
			is("") // it asks for nothing
		}
		if t.Place != nil {
			if change.Place = *t.Place; !labels.IsPlace(change.Place) || labels.NeedsTimer(change.Place) && t.Timer == nil {
				is("/place")
			}
		}
		if t.Arrived != nil {
			change.Arrived = *t.Arrived
		} else if t.Place != nil || t.Read != nil && *t.Read {
			is("/arrived")
		}
		if had[t.Id] {
			is("/id")
		}
		named := map[string]bool{}
		label := func(id, name string, n int) {
			if named[id] || !labels.IsByHand(id) && !ownlabels.IsID(id) {
				is(fmt.Sprintf("/%s/%d", name, n))
			}
			named[id] = true
		}
		for n, id := range change.PutOn {
			label(id, "putOn", n)
		}
		for n, id := range change.TakeOff {
			label(id, "takeOff", n)
		}
		had[t.Id] = true
		changes = append(changes, change)
	}
	return changes, wrong
}

// maxDaysAhead is how far ahead a timer can be.
const maxDaysAhead = 400

// canBeDay says whether a timer can be for this day. One that has passed can, as an undo may put back a timer that is late.
// Today is a day later in some time zones than in UTC, so one day more is allowed.
func canBeDay(day string, now time.Time) bool {
	at, err := time.Parse(time.DateOnly, day)
	return err == nil && !at.After(now.UTC().AddDate(0, 0, maxDaysAhead+1))
}

func labelsIn(ids []api.LabelOnThread) (found []string) {
	for _, id := range ids {
		found = append(found, string(id))
	}
	return found
}

// wrongLabels says where the request has the labels that there aren't.
func wrongLabels(err *modify.LabelError) (wrong []api.ErrorField) {
	for _, l := range err.Labels {
		list := "takeOff"
		if l.On {
			list = "putOn"
		}
		wrong = append(wrong, api.ErrorField{In: api.ErrorFieldInBody, Name: fmt.Sprintf("/threads/%d/%s/%d", l.Change, list, l.Index)})
	}
	return wrong
}

func invalid(fields []api.ErrorField) api.Error {
	return api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindInvalidRequest, Fields: fields}}
}

func conflict(fields ...api.ErrorField) api.Error {
	return api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindConflict, Fields: fields}}
}
