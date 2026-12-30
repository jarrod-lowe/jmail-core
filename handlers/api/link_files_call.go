package api

import (
	"context"
	"errors"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/links"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// LinkFiles answers POST /v1/accounts/{acct}/files:link, with a link to download each file. It has the same answer for an
// account that isn't the caller's as for one that isn't there.
func (h *Handler) LinkFiles(
	ctx context.Context, request api.LinkFilesRequest, caller limits.Limits,
) (api.LinkFilesReply, error) {
	reading, err := caller.OneAccount(ctx, request.Acct)
	if errors.Is(err, limits.ErrRefused) {
		return api.LinkFiles404{Body: notFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	stored, err := caller.StoredFiles(ctx, request.Acct)
	if err != nil {
		return nil, err
	}
	wanted := make([]links.Wanted, len(request.Body.Files))
	for i, f := range request.Body.Files {
		wanted[i] = links.Wanted{Message: f.Message, File: f.File}
	}
	signed, err := links.New(reading, stored, h.table, h.bucket, request.Acct).Sign(ctx, wanted)
	if err != nil {
		return nil, err
	}
	reply := api.FileLinks{Files: make([]api.FileLink, len(wanted)), ExpiresAt: signed.ExpiresAt}
	for i, w := range wanted {
		reply.Files[i] = api.FileLink{Message: w.Message, File: w.File, Url: unlessEmpty(signed.URLs[i])}
		if signed.URLs[i] == "" {
			reply.Files[i].Problem = new(api.FileLinkProblemNotFound)
		}
	}
	return api.LinkFiles200{CacheControl: api.LinkFiles200CacheControlNoStore, Body: reply}, nil
}
