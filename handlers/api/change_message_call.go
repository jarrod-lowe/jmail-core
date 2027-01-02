package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/registry"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
	"golang.org/x/sync/errgroup"
)

// ChangeMessage answers PATCH /v1/accounts/{acct}/messages/{message}, with the version that the message has with this change,
// and its thread as it is now. It has the same answer for an account that isn't the caller's as for a message that isn't there.
func (h *Handler) ChangeMessage(
	ctx context.Context, request api.ChangeMessageRequest, caller limits.Limits,
) (api.ChangeMessageReply, error) {
	saved, err := h.changeMessage(ctx, request, caller)
	if err == nil {
		return api.ChangeMessage200{CacheControl: api.ChangeMessage200CacheControlNoStore, Body: saved}, nil
	}
	switch status, body := messageProblem(err); status {
	case http.StatusBadRequest:
		return api.ChangeMessage400{Body: body}, nil
	case http.StatusForbidden:
		return api.ChangeMessage403{Body: body}, nil
	case http.StatusNotFound:
		return api.ChangeMessage404{Body: body}, nil
	case http.StatusConflict:
		return api.ChangeMessage409{Body: body}, nil
	}
	return nil, err
}

func (h *Handler) changeMessage(ctx context.Context, request api.ChangeMessageRequest, caller limits.Limits) (api.SavedMessage, error) {
	var config, adding, types aws.Config
	var user users.User
	group, reading := errgroup.WithContext(ctx)
	group.Go(func() (err error) {
		config, user, err = h.changing(reading, request.Acct, request.Caller, caller)
		return err
	})
	group.Go(func() (err error) {
		adding, err = caller.NewFiles(reading, request.Acct)
		return err
	})
	group.Go(func() (err error) {
		types, err = caller.Manifests(reading)
		return err
	})
	if err := group.Wait(); err != nil {
		return api.SavedMessage{}, err
	}
	client := dynamodb.NewFromConfig(config)
	message, err := threads.ReadMessage(ctx, client, h.table, request.Acct, request.Message)
	if errors.Is(err, threads.ErrNotFound) {
		err = intake.ErrNotThere
	}
	if err != nil {
		return api.SavedMessage{}, err
	}
	manifest, err := registry.Read(ctx, dynamodb.NewFromConfig(types), h.table, message.Type)
	if err != nil && !errors.Is(err, registry.ErrNotRegistered) {
		return api.SavedMessage{}, err
	}
	changed, err := intake.New(config, adding, h.table, h.bucket, request.Acct).Change(ctx, h.listeners(config), intake.Changing{
		Writing: writingOf(request.IdempotencyKey, user.ID, manifest, writtenIn(request.Body.Fields)),
		Message: request.Message, From: request.Body.Version,
	})
	if err != nil {
		return api.SavedMessage{}, err
	}
	thread, err := lists.ReadThread(ctx, client, h.table, request.Acct, changed.ThreadID)
	if err != nil {
		return api.SavedMessage{}, err
	}
	return api.SavedMessage{MessageId: changed.MessageID, Version: changed.Version, Thread: listed(thread)}, nil
}
