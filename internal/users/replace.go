package users

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dirlog"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// Person is a user with all that is theirs.
type Person struct {
	User
	Accounts []string // the IDs of the accounts that they are a member of
	Logins   []Login
}

// Why a user's logins can't be replaced.
var (
	ErrNoUser  = errors.New("there is no such user")
	ErrTaken   = errors.New("the login belongs to a user already")
	ErrChanged = errors.New("the user's logins have changed since they were read")
	ErrTooMany = errors.New("the user has too many logins and accounts to change at once")
)

const maxWrites = 100 // DynamoDB's most for one transaction

// Find is the user with this ID.
func Find(ctx context.Context, client *dynamodb.Client, table, id string) (Person, error) {
	found, err := partition(ctx, client, table, userPrefix+id)
	if err != nil {
		return Person{}, fmt.Errorf("read the rows of a user: %w", err)
	}
	var p Person
	for _, row := range found {
		sort, _ := row[rows.SK].(*types.AttributeValueMemberS)
		if sort == nil {
			continue
		}
		if account, ok := strings.CutPrefix(sort.Value, accountPrefix); ok {
			p.Accounts = append(p.Accounts, account)
		} else if login, ok := strings.CutPrefix(sort.Value, loginPrefix); ok {
			issuer, subject, _ := strings.Cut(login, "#") // an issuer never has a #
			p.Logins = append(p.Logins, Login{Issuer: issuer, Subject: subject})
		} else if name, _ := row["name"].(*types.AttributeValueMemberS); sort.Value == metaSort && name != nil {
			p.User = User{ID: id, Name: name.Value}
		}
	}
	if p.ID == "" {
		return Person{}, ErrNoUser
	}
	return p, nil
}

// Replace makes the login the only one of the person, who is as Find gave them. It adds the login and removes all of
// theirs in one transaction, which also records that in the list of changes. Their accounts stay as they are.
func Replace(ctx context.Context, client *dynamodb.Client, table string, was Person, l Login) error {
	for try := range createTries {
		wait(try)
		// Every change to the rows below counts this up. So it is read first, and then the write fails if any of them has
		// changed since.
		last, err := dirlog.Last(ctx, client, table)
		if err != nil {
			return err
		}
		now, err := Find(ctx, client, table, was.ID)
		if err != nil {
			return err
		}
		if !slices.Equal(now.Logins, was.Logins) {
			return ErrChanged
		}
		if _, err := Of(ctx, client, table, l); !errors.Is(err, ErrNobody) {
			if err == nil {
				err = ErrTaken
			}
			return err
		}
		items := loginItems(l, now.User, now.Accounts)
		old, err := oldRows(ctx, client, table, now)
		if err != nil {
			return err
		}
		writes := make([]types.TransactWriteItem, 0, len(items)+len(old)+2)
		for _, row := range items {
			writes = append(writes, types.TransactWriteItem{Put: &types.Put{
				TableName: &table, Item: row, ConditionExpression: aws.String("attribute_not_exists(PK)"),
			}})
		}
		for _, key := range old {
			writes = append(writes, types.TransactWriteItem{Delete: &types.Delete{TableName: &table, Key: key}})
		}
		writes = append(writes, dirlog.Record(table, last, time.Now(), items, old)...)
		if len(writes) > maxWrites {
			return ErrTooMany
		}
		_, err = client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: writes})
		cancelled, ok := errors.AsType[*types.TransactionCanceledException](err)
		switch {
		case err == nil:
			return nil
		case !ok || !slices.ContainsFunc(cancelled.CancellationReasons, lost):
			return fmt.Errorf("replace a login: %w", err)
		}
	}
	return errors.New("other changes kept coming first")
}

// oldRows are the keys of all the rows about the person's logins.
func oldRows(ctx context.Context, client *dynamodb.Client, table string, p Person) ([]rows.Item, error) {
	var keys []rows.Item
	for _, l := range p.Logins {
		keys = append(keys, item(userPrefix+p.ID, l.Partition()))
		found, err := partition(ctx, client, table, l.Partition())
		if err != nil {
			return nil, fmt.Errorf("read the rows of an old login: %w", err)
		}
		for _, row := range found {
			keys = append(keys, rows.Item{rows.PK: row[rows.PK], rows.SK: row[rows.SK]})
		}
	}
	return keys, nil
}

// partition is every row of a partition.
func partition(ctx context.Context, client *dynamodb.Client, table, key string) ([]rows.Item, error) {
	var found []rows.Item
	pages := dynamodb.NewQueryPaginator(client, &dynamodb.QueryInput{
		TableName: &table, ConsistentRead: aws.Bool(true), KeyConditionExpression: aws.String(rows.PK + " = :pk"),
		ExpressionAttributeValues: rows.Item{":pk": rows.Text(key)},
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		found = append(found, page.Items...)
	}
	return found, nil
}
