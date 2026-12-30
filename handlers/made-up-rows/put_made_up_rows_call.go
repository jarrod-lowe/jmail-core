package madeuprows

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/addresses"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/made-up-rows"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/made-up-rows/limits"
)

// PutMadeUpRows answers PUT /sys/v1/checks/made-up-rows. It writes two made-up accounts with an address each, and
// makes the caller a member of the first. A repeat changes nothing. It leaves the list of changes to the directory
// alone, as nobody needs these rows back after a restore: the tests write them each time.
//
// Only a login for tests may call it, so that no person gets a made-up account. Such a login is an app that logs in as
// itself, and a person never is the app.
func (h *Handler) PutMadeUpRows(
	ctx context.Context, request api.PutMadeUpRowsRequest, caller limits.Limits,
) (api.PutMadeUpRowsReply, error) {
	login := request.Caller
	if login.Subject == "" || login.Subject != login.Client {
		return api.PutMadeUpRows403{Body: api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindForbidden}}}, nil
	}
	config, err := caller.MadeUp(ctx)
	if err != nil {
		return nil, err
	}
	settings := rows.Settings{Language: madeup.Language}
	var writes []types.TransactWriteItem
	items := []rows.Item{
		rows.Membership(login.Issuer, login.Subject, madeup.Account),
		rows.SettingsItem(madeup.Account, settings),
		rows.SettingsItem(madeup.OtherAccount, settings),
	}
	for account, address := range map[string]string{
		madeup.Account:      madeup.Address,
		madeup.OtherAccount: madeup.OtherAddress,
	} {
		claim := addresses.Claim{Address: addresses.Address{Kind: madeup.AddressKind, Value: address}, Account: account}
		items = append(items, claim.Items()...)
	}
	for _, item := range items {
		writes = append(writes, types.TransactWriteItem{Put: &types.Put{TableName: &h.table, Item: item}})
	}
	_, err = dynamodb.NewFromConfig(config).TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: writes})
	if err != nil {
		return nil, fmt.Errorf("write the made-up rows: %w", err)
	}
	return api.PutMadeUpRows204{}, nil
}
