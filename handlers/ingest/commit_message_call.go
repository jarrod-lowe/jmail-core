package ingest

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/registry"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/ingest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/ingest/limits"
)

// CommitMessage answers POST /sys/v1/types/{type}/accounts/{acct}/messages:commit, with the IDs of the message and its
// thread once core has the message.
func (h *Handler) CommitMessage(
	ctx context.Context, request api.CommitMessageRequest, caller limits.Limits,
) (api.CommitMessageReply, error) {
	// The contract has rules that the API's document can't say, so its own code has the last word.
	data, err := json.Marshal(request.Body)
	if err != nil {
		return nil, errors.New("write the envelope again as JSON") // the cause could have a value in it
	}
	envelope, err := contract.ParseEnvelope(data)
	var broken *contract.Error
	if errors.As(err, &broken) {
		return badEnvelope(broken.Path), nil
	}
	if err != nil {
		return nil, err
	}
	manifest, err := h.manifestOf(ctx, request.Type, caller)
	if errors.Is(err, registry.ErrNotRegistered) {
		return api.CommitMessage409{Body: notRegistered()}, nil
	}
	if err != nil {
		return nil, err
	}
	config, err := caller.OneAccount(ctx)
	if err != nil {
		return nil, err
	}
	adding, err := caller.NewFiles(ctx)
	if err != nil {
		return nil, err
	}
	committed, err := intake.New(config, adding, h.table, h.bucket, request.Acct).
		Commit(ctx, h.listeners(config), manifest, envelope)
	var invalid *intake.InvalidError
	switch {
	case errors.As(err, &invalid):
		return badEnvelope(invalid.Path), nil
	case errors.Is(err, intake.ErrNoAccount):
		return api.CommitMessage404{Body: api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindNotFound}}}, nil
	case errors.Is(err, intake.ErrPrepareAgain):
		return api.CommitMessage409{Body: api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindConflict}}}, nil
	case err != nil:
		return nil, err
	}
	return api.CommitMessage200{Body: api.Committed{MessageId: committed.MessageID, ThreadId: committed.ThreadID}}, nil
}

func badEnvelope(path string) api.CommitMessage400 {
	return api.CommitMessage400{Body: api.Error{Error: api.ErrorError{
		Kind:   api.ErrorErrorKindInvalidRequest,
		Fields: []api.ErrorField{{In: api.ErrorFieldInBody, Name: path}},
	}}}
}
