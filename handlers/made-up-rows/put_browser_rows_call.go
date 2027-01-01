package madeuprows

import (
	"context"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/made-up-rows"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/made-up-rows/limits"
)

// PutBrowserRows answers PUT /sys/v1/checks/browser-rows. It writes the made-up account for the browser tests of a client,
// with its address, and makes the caller's login that of its only member. Only a login for tests may call it.
func (h *Handler) PutBrowserRows(
	ctx context.Context, request api.PutBrowserRowsRequest, caller limits.Limits,
) (api.PutBrowserRowsReply, error) {
	if !forTests(request.Caller) {
		return api.PutBrowserRows403{Body: api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindForbidden}}}, nil
	}
	err := h.write(ctx, caller.Browser, request.Caller, users.User{ID: madeup.BrowserUser, Name: madeup.BrowserUserName},
		account{madeup.BrowserAccount, madeup.BrowserAccountName, madeup.BrowserAddress, true},
	)
	if err != nil {
		return nil, err
	}
	return api.PutBrowserRows204{}, nil
}
