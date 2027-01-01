// Package users says who the users are, which logins are theirs, and which accounts they are members of. It is the only
// package of core's own that reads or writes the rows about that. Accounts belong to the user and never to a login, so
// that a login can be added or replaced. rdk's code also reads the memberships of a login: see rdk/api.yaml.
package users

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dirlog"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// Login is what a token says of its caller. The issuer and the subject name a person only together.
type Login struct{ Issuer, Subject string }

// Partition is the partition key of the login's rows. rdk/api.yaml and rdk/made-up-rows.yaml have the same key. The
// user's own row about the login has it as its sort key.
func (l Login) Partition() string { return loginPrefix + l.Issuer + "#" + l.Subject }

const (
	loginPrefix   = "LOGIN#"
	userPrefix    = "USER#"
	metaSort      = "META"
	accountPrefix = "ACCT#"
	accountList   = "ACCTS" // the partition with every account
	owner         = "owner" // the only role so far
)

// User is a person.
type User struct{ ID, Name string }

// MaxName is the most characters that the name of a user or an account has. api/openapi.yaml says so too.
const MaxName = 100

// GoodName says whether this can be the name of a user or an account.
func GoodName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= MaxName &&
		strings.TrimSpace(name) == name && !strings.ContainsFunc(name, unicode.IsControl)
}

// Items are the rows that make the login the user's, and the user a member of the accounts. The login's own rows have a
// copy of the user's name and of the membership, so that one partition says what a request needs to know.
func Items(l Login, u User, accounts ...string) []rows.Item {
	items := append(loginItems(l, u, accounts), item(userPrefix+u.ID, metaSort, "name", u.Name))
	for _, account := range accounts {
		items = append(items, item(userPrefix+u.ID, accountPrefix+account, "role", owner))
	}
	return items
}

// loginItems are the rows that make the login the user's.
func loginItems(l Login, u User, accounts []string) []rows.Item {
	items := []rows.Item{
		item(userPrefix+u.ID, l.Partition()),
		item(l.Partition(), metaSort, "user", u.ID, "name", u.Name),
	}
	for _, account := range accounts {
		items = append(items, item(l.Partition(), accountPrefix+account))
	}
	return items
}

// item is a row with these fields, each a name and its text.
func item(partition, sort string, fields ...string) rows.Item {
	made := rows.Item{rows.PK: rows.Text(partition), rows.SK: rows.Text(sort)}
	for pair := range slices.Chunk(fields, 2) {
		made[pair[0]] = rows.Text(pair[1])
	}
	return made
}

// ErrNobody is the error for a login that belongs to no user.
var ErrNobody = errors.New("the login belongs to no user")

// Of is the user that the login belongs to.
func Of(ctx context.Context, client *dynamodb.Client, table string, l Login) (User, error) {
	reply, err := client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &table, Key: item(l.Partition(), metaSort), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return User{}, fmt.Errorf("read whose a login is: %w", err)
	}
	if len(reply.Item) == 0 {
		return User{}, ErrNobody
	}
	return userOf(reply.Item)
}

func userOf(login rows.Item) (User, error) {
	id, _ := login["user"].(*types.AttributeValueMemberS)
	name, _ := login["name"].(*types.AttributeValueMemberS)
	if id == nil || name == nil {
		return User{}, errors.New("the row of a login has no user, or not their name")
	}
	return User{ID: id.Value, Name: name.Value}, nil
}

// Created is what Create made or found.
type Created struct {
	New      bool // false if the login had a user already, and nothing changed
	User     User
	Accounts []string // the IDs of the accounts that the login can see
}

const createTries = 10

// Create makes a user with this name, whose login this is, and an account of their own with these settings, all in one
// transaction. It also records that in the list of changes. If the login has a user already, it changes nothing.
func Create(
	ctx context.Context, client *dynamodb.Client, table string, l Login, name string, settings rows.Settings,
) (Created, error) {
	for try := range createTries {
		wait(try)
		found, err := find(ctx, client, table, l)
		if err == nil || !errors.Is(err, ErrNobody) {
			return found, err
		}
		last, err := dirlog.Last(ctx, client, table)
		if err != nil {
			return Created{}, err
		}
		user, account := User{ID: newID(), Name: name}, newID()
		items := append(Items(l, user, account), item(accountList, account), rows.SettingsItem(account, settings))
		writes := make([]types.TransactWriteItem, len(items))
		for i, row := range items {
			writes[i].Put = &types.Put{TableName: &table, Item: row, ConditionExpression: aws.String("attribute_not_exists(PK)")}
		}
		writes = append(writes, dirlog.Record(table, last, time.Now(), items, nil)...)
		_, err = client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: writes})
		cancelled, ok := errors.AsType[*types.TransactionCanceledException](err)
		switch {
		case err == nil:
			return Created{New: true, User: user, Accounts: []string{account}}, nil
		case !ok || !slices.ContainsFunc(cancelled.CancellationReasons, lost):
			return Created{}, fmt.Errorf("write a user: %w", err)
		}
	}
	return Created{}, errors.New("other changes kept coming first")
}

// wait lets the change that came first go through, before the next try.
func wait(try int) {
	if try > 0 {
		time.Sleep(mathrand.N(time.Duration(try) * 50 * time.Millisecond)) //nolint:gosec // it needn't be hard to guess
	}
}

// find is whose the login is, with its accounts.
func find(ctx context.Context, client *dynamodb.Client, table string, l Login) (Created, error) {
	reply, err := client.Query(ctx, &dynamodb.QueryInput{
		TableName: &table, ConsistentRead: aws.Bool(true), KeyConditionExpression: aws.String(rows.PK + " = :pk"),
		ExpressionAttributeValues: rows.Item{":pk": rows.Text(l.Partition())},
	})
	if err != nil {
		return Created{}, fmt.Errorf("read the rows of a login: %w", err)
	}
	var found Created
	for _, row := range reply.Items {
		sort, _ := row[rows.SK].(*types.AttributeValueMemberS)
		if sort == nil {
			continue
		}
		if account, ok := strings.CutPrefix(sort.Value, accountPrefix); ok {
			found.Accounts = append(found.Accounts, account)
		} else if sort.Value == metaSort {
			if found.User, err = userOf(row); err != nil {
				return Created{}, err
			}
		}
	}
	switch {
	case found.User.ID != "":
		return found, nil
	case len(found.Accounts) > 0:
		return Created{}, errors.New("the login has an account, but no user: its rows have to be put right by hand")
	}
	return Created{}, ErrNobody
}

// Accounts gives the IDs of all accounts.
func Accounts(ctx context.Context, client *dynamodb.Client, table string) ([]string, error) {
	found, err := partition(ctx, client, table, accountList)
	if err != nil {
		return nil, fmt.Errorf("read which accounts there are: %w", err)
	}
	ids := make([]string, len(found))
	for i, row := range found {
		id, ok := row[rows.SK].(*types.AttributeValueMemberS)
		if !ok {
			return nil, errors.New("the row of an account has no ID")
		}
		ids[i] = id.Value
	}
	return ids, nil
}

// newID is random, with small letters and digits only, as it becomes part of the names of rows and files.
func newID() string { return strings.ToLower(rand.Text()) }

func lost(r types.CancellationReason) bool {
	code := aws.ToString(r.Code)
	return code == "ConditionalCheckFailed" || code == "TransactionConflict"
}
