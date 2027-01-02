package api

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modify"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// ModifyMessages answers POST /v1/accounts/{acct}/messages:modify, with the thread as it is after the change. It has the
// same answer for an account that isn't the caller's as for a thread or a message that isn't there.
func (h *Handler) ModifyMessages(
	ctx context.Context, request api.ModifyMessagesRequest, caller limits.Limits,
) (api.ModifyMessagesReply, error) {
	if twice := twiceIn(request.Body.Messages); twice != nil {
		return api.ModifyMessages400{Body: invalid(wrongMessages(twice))}, nil
	}
	config, user, err := h.changing(ctx, request.Acct, request.Caller, caller)
	switch {
	case errors.Is(err, limits.ErrRefused):
		return api.ModifyMessages404{Body: notFound()}, nil
	case errors.Is(err, users.ErrNobody):
		return api.ModifyMessages403{Body: forbidden()}, nil
	case err != nil:
		return nil, err
	}

	thread, err := modify.New(dynamodb.NewFromConfig(config), h.table, request.Acct, user.ID, h.listeners(config)).
		MarkMessages(ctx, request.IdempotencyKey, request.Body.Thread, request.Body.Messages, request.Body.Seen)
	var own *modify.OwnError
	switch {
	case errors.Is(err, modify.ErrNotFound):
		return api.ModifyMessages404{Body: notFound()}, nil
	case errors.As(err, &own):
		return api.ModifyMessages400{Body: invalid(wrongMessages(own.Messages))}, nil
	case errors.Is(err, repeats.ErrKeyUsed):
		return api.ModifyMessages409{Body: conflict(api.ErrorField{In: api.ErrorFieldInHeader, Name: "Idempotency-Key"})}, nil
	case errors.Is(err, commit.ErrConflict):
		return api.ModifyMessages409{Body: conflict()}, nil
	case err != nil:
		return nil, err
	}
	return api.ModifyMessages200{
		CacheControl: api.ModifyMessages200CacheControlNoStore, Body: api.ModifiedMessages{Thread: listed(thread)},
	}, nil
}

// twiceIn says where a list has what it has already.
func twiceIn(ids []string) (places []int) {
	had := map[string]bool{}
	for i, id := range ids {
		if had[id] {
			places = append(places, i)
		}
		had[id] = true
	}
	return places
}

// wrongMessages says where the request has the messages that can't be marked.
func wrongMessages(places []int) (wrong []api.ErrorField) {
	for _, i := range places {
		wrong = append(wrong, api.ErrorField{In: api.ErrorFieldInBody, Name: fmt.Sprintf("/messages/%d", i)})
	}
	return wrong
}
