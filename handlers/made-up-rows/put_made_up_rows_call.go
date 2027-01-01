package madeuprows

import (
	"context"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/made-up-rows"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/made-up-rows/limits"
)

// PutMadeUpRows answers PUT /sys/v1/checks/made-up-rows. It writes three made-up accounts with an address each,
// and makes the caller's login the made-up user's, who is a member of the first and the last. Only a login for tests may call it.
func (h *Handler) PutMadeUpRows(
	ctx context.Context, request api.PutMadeUpRowsRequest, caller limits.Limits,
) (api.PutMadeUpRowsReply, error) {
	if !forTests(request.Caller) {
		return api.PutMadeUpRows403{Body: api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindForbidden}}}, nil
	}
	err := h.write(ctx, caller.MadeUp, request.Caller, users.User{ID: madeup.User, Name: madeup.UserName},
		account{madeup.Account, madeup.AccountName, madeup.Address, true},
		account{madeup.OtherAccount, madeup.OtherAccountName, madeup.OtherAddress, false},
		account{madeup.ProofAccount, madeup.ProofAccountName, madeup.ProofAddress, true},
	)
	if err != nil {
		return nil, err
	}
	return api.PutMadeUpRows204{}, nil
}
