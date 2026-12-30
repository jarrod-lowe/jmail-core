package ingest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/registry"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/ingest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/ingest/limits"
)

// PrepareMessage answers POST /sys/v1/types/{type}/accounts/{acct}/messages:prepare, with the message's ID and a link
// to upload each of its files.
func (h *Handler) PrepareMessage(
	ctx context.Context, request api.PrepareMessageRequest, caller limits.Limits,
) (api.PrepareMessageReply, error) {
	files := make([]intake.File, len(request.Body.Files))
	seen := map[string]bool{}
	for i, f := range request.Body.Files {
		if seen[f.Id] {
			return api.PrepareMessage400{Body: api.Error{Error: api.ErrorError{
				Kind:   api.ErrorErrorKindInvalidRequest,
				Fields: []api.ErrorField{{In: api.ErrorFieldInBody, Name: fmt.Sprintf("/files/%d/id", i)}},
			}}}, nil
		}
		seen[f.Id] = true
		files[i] = intake.File{ID: f.Id, Role: string(f.Role), Size: f.Size, SHA256: f.Sha256, MediaType: f.MediaType}
		if f.Charset != nil {
			files[i].Charset = *f.Charset
		}
	}
	_, err := h.manifestOf(ctx, request.Type, caller)
	if errors.Is(err, registry.ErrNotRegistered) {
		return api.PrepareMessage409{Body: notRegistered()}, nil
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
	prepared, err := intake.New(config, adding, h.table, h.bucket, request.Acct).
		Prepare(ctx, request.Type, request.Body.DedupeKey, files)
	if errors.Is(err, intake.ErrNoAccount) {
		return api.PrepareMessage404{Body: api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindNotFound}}}, nil
	}
	if err != nil {
		return nil, err
	}
	body := api.Prepared{MessageId: prepared.MessageID, Exists: prepared.Exists}
	if !prepared.Exists {
		body.ExpiresAt = &prepared.ExpiresAt
	}
	for _, u := range prepared.Uploads {
		headers := make([]api.Header, 0, len(u.Headers))
		for _, name := range slices.Sorted(maps.Keys(u.Headers)) {
			headers = append(headers, api.Header{Name: name, Value: u.Headers[name]})
		}
		body.Uploads = append(body.Uploads, api.Upload{Id: api.FileId(u.ID), Url: u.URL, Headers: headers})
	}
	return api.PrepareMessage200{Body: body}, nil
}
