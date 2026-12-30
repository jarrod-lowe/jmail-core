// Package addresses says which account owns which address. It is the only package that reads or writes the
// rows about that. Core knows nothing of what an address means: it compares them exactly as they are.
package addresses

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dirlog"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// Address is an address of any kind.
type Address struct{ Kind, Value string }

func (a Address) text() string { return a.Kind + "#" + a.Value }

// maxKey is the most bytes that DynamoDB takes in a sort key, which the account's own row has the address in.
const maxKey = 1024

// Fits says whether the address is short enough to be claimed.
func (a Address) Fits() bool { return len(a.text()) <= maxKey }

// Claim gives an address to an account.
type Claim struct {
	Address Address
	Account string
}

// Items are the rows of a claim: who owns the address, and the address as one of the account's own.
func (c Claim) Items() []rows.Item {
	owner := ownerKey(c.Address)
	owner["account"] = rows.Text(c.Account)
	return []rows.Item{owner, {rows.PK: rows.Text(rows.OwnPartition(c.Account)), rows.SK: rows.Text(c.Address.text())}}
}

func ownerKey(a Address) rows.Item {
	return rows.Item{rows.PK: rows.Text("ADDR#" + a.text()), rows.SK: rows.Text("META")}
}

// Owner is the account that owns the first of the addresses that anybody owns, or nothing if nobody owns any.
func Owner(ctx context.Context, client *dynamodb.Client, table string, candidates []Address) (string, error) {
	for _, a := range candidates {
		if !a.Fits() {
			continue // so nobody can have claimed it
		}
		reply, err := client.GetItem(ctx, &dynamodb.GetItemInput{
			TableName: &table, Key: ownerKey(a), ConsistentRead: aws.Bool(true),
		})
		if err != nil {
			return "", fmt.Errorf("read who owns an address: %w", err)
		}
		if len(reply.Item) == 0 {
			continue
		}
		account, _ := reply.Item["account"].(*types.AttributeValueMemberS)
		if account == nil {
			return "", errors.New("the row of an address has no account")
		}
		return account.Value, nil
	}
	return "", nil
}

// Why an address can't be claimed.
var (
	ErrTooLong   = errors.New("the address is too long")
	ErrTaken     = errors.New("another account owns the address")
	ErrNoAccount = errors.New("there is no such account")
)

const claimTries = 10

// Write stores the claim, and records it in the list of changes. It says whether anything changed: it doesn't
// if the account owns the address already.
func (c Claim) Write(ctx context.Context, client *dynamodb.Client, table string) (bool, error) {
	if !c.Address.Fits() {
		return false, ErrTooLong
	}
	for try := range claimTries {
		if try > 0 { // another change came first, so read again
			time.Sleep(rand.N(time.Duration(try) * 50 * time.Millisecond)) //nolint:gosec // it needn't be hard to guess
		}
		owner, err := Owner(ctx, client, table, []Address{c.Address})
		switch {
		case err != nil:
			return false, err
		case owner == c.Account:
			return false, nil
		case owner != "":
			return false, ErrTaken
		}
		last, err := dirlog.Last(ctx, client, table)
		if err != nil {
			return false, err
		}
		items := c.Items()
		writes := []types.TransactWriteItem{
			{ConditionCheck: &types.ConditionCheck{
				TableName: &table, Key: rows.SettingsKey(c.Account), ConditionExpression: aws.String("attribute_exists(PK)"),
			}},
			{Put: &types.Put{TableName: &table, Item: items[0], ConditionExpression: aws.String("attribute_not_exists(PK)")}},
			{Put: &types.Put{TableName: &table, Item: items[1]}},
		}
		writes = append(writes, dirlog.Record(table, last, time.Now(), items, nil)...)
		_, err = client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: writes})
		cancelled, ok := errors.AsType[*types.TransactionCanceledException](err)
		switch {
		case err == nil:
			return true, nil
		case ok && len(cancelled.CancellationReasons) > 0 && failed(cancelled.CancellationReasons[0]):
			return false, ErrNoAccount
		case !ok || !slices.ContainsFunc(cancelled.CancellationReasons, lost):
			return false, fmt.Errorf("write a claim: %w", err)
		}
	}
	return false, errors.New("other changes kept coming first")
}

func failed(r types.CancellationReason) bool { return aws.ToString(r.Code) == "ConditionalCheckFailed" }

func lost(r types.CancellationReason) bool {
	return failed(r) || aws.ToString(r.Code) == "TransactionConflict"
}
