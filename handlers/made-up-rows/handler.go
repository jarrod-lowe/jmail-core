// Package madeuprows writes the made-up accounts that the tests after a deployment use. It is apart from
// the function api, so that api can't change who is a member of what.
package madeuprows

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/addresses"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

// Handler is the code behind the made-up-rows function.
type Handler struct {
	table string           // the name of core's table
	now   func() time.Time // for tests
}

// New runs once per cold start.
func New(_ context.Context) (*Handler, error) {
	table := os.Getenv("MAIN_TABLE_NAME")
	if table == "" {
		return nil, errors.New("MAIN_TABLE_NAME is not set")
	}
	return &Handler{table: table, now: time.Now}, nil
}

// account is a made-up account with its address.
type account struct{ id, name, address string }

// forTests says whether the caller is a login for tests, so that no person gets a made-up account. Such a login is an app
// that logs in as itself, and a person never is the app.
func forTests(login httpapi.Login) bool {
	return login.Subject != "" && login.Subject == login.Client
}

// write makes the caller's login the user's, who is a member of the first account, and writes the accounts. It removes the
// rows with the keys in gone. A repeat changes nothing. It leaves the list of changes to the directory alone, as nobody needs
// these rows back after a restore: the tests write them each time. It leaves the list of all accounts alone too, so that no
// sweep takes these for real ones.
func (h *Handler) write(
	ctx context.Context, limit func(context.Context) (aws.Config, error), login httpapi.Login, user users.User,
	gone []rows.Item, accounts ...account,
) error {
	config, err := limit(ctx)
	if err != nil {
		return err
	}
	items := users.Items(users.Login{Issuer: login.Issuer, Subject: login.Subject}, user, accounts[0].id)
	for _, a := range accounts {
		items = append(items, rows.SettingsItem(a.id, rows.Settings{Name: a.name, Language: madeup.Language}))
		claim := addresses.Claim{Address: addresses.Address{Kind: madeup.AddressKind, Value: a.address}, Account: a.id}
		items = append(items, claim.Items()...)
	}
	writes := make([]types.TransactWriteItem, len(items))
	for i, item := range items {
		writes[i].Put = &types.Put{TableName: &h.table, Item: item}
	}
	for _, key := range gone {
		writes = append(writes, types.TransactWriteItem{Delete: &types.Delete{TableName: &h.table, Key: key}})
	}
	_, err = dynamodb.NewFromConfig(config).TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: writes})
	if err != nil {
		return fmt.Errorf("write the made-up rows: %w", err)
	}
	return nil
}
