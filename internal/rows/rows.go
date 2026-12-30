// Package rows has the keys of the rows that core reads so far, as "Keys" in DATA-MODEL.md gives them,
// and reads and writes them. What a caller may reach is up to the client's credentials.
package rows

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// The table's keys.
const (
	PK = "PK"
	SK = "SK"
)

// TTL is when a row expires, in seconds since 1970.
const TTL = "ttl"

// Rev is a random stamp, which every change of a row replaces. It says whether a row is still as it was read.
const Rev = "rev"

// Item is one row, as DynamoDB has it.
type Item = map[string]types.AttributeValue

// LoginPartition is the partition key of the rows of a login, which only the token's issuer and subject together name.
// rdk/api.yaml and rdk/made-up-rows.yaml have the same key.
func LoginPartition(issuer, subject string) string { return "LOGIN#" + issuer + "#" + subject }

// Membership makes that login a member of the account.
func Membership(issuer, subject, account string) Item {
	return Item{PK: Text(LoginPartition(issuer, subject)), SK: Text("ACCT#" + account)}
}

// Settings are an account's own.
type Settings struct {
	Language string
}

// StatePartition is the partition key of the rows about an account itself.
func StatePartition(account string) string { return "A#" + account + "#STATE" }

const settingsSort = "META"

// SettingsKey is the key of the row with an account's settings, which every account has.
func SettingsKey(account string) Item {
	return Item{PK: Text(StatePartition(account)), SK: Text(settingsSort)}
}

// SettingsItem is the row with an account's settings.
func SettingsItem(account string, s Settings) Item {
	item := SettingsKey(account)
	item["language"] = Text(s.Language)
	return item
}

// ErrNoSettings is the error for an account that has no row with settings.
var ErrNoSettings = errors.New("the account has no settings")

// ReadSettings reads an account's settings.
func ReadSettings(ctx context.Context, client *dynamodb.Client, table, account string) (Settings, error) {
	reply, err := client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      &table,
		Key:            SettingsKey(account),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return Settings{}, fmt.Errorf("read an account's settings: %w", err)
	}
	if len(reply.Item) == 0 {
		return Settings{}, ErrNoSettings
	}
	language, ok := reply.Item["language"].(*types.AttributeValueMemberS)
	if !ok {
		return Settings{}, errors.New("an account's settings have no language")
	}
	return Settings{Language: language.Value}, nil
}

// MessagePartition is the partition key of a message's own rows.
func MessagePartition(account, message string) string { return "A#" + account + "#M#" + message }

// MessageKey is the key of the row with a message, which every message has.
func MessageKey(account, message string) Item {
	return Item{PK: Text(MessagePartition(account, message)), SK: Text("META")}
}

// MessageInThread is the key of the row that puts a message in a thread. A thread's messages sort by their time, for
// which 15 digits are enough until after the year 9999. The time isn't before 1970.
func MessageInThread(account, thread, message string, at time.Time) Item {
	return Item{
		PK: Text(ThreadPartition(account, thread)), SK: Text(fmt.Sprintf("M#%015d#%s", at.UnixMilli(), message)),
	}
}

// ThreadPartition is the partition key of a thread's rows.
func ThreadPartition(account, thread string) string { return "A#" + account + "#T#" + thread }

// ThreadKey is the key of the row with a thread, which every thread has.
func ThreadKey(account, thread string) Item {
	return Item{PK: Text(ThreadPartition(account, thread)), SK: Text("META")}
}

// ListPartition is the partition key of the threads in a list, which is any label.
func ListPartition(account, list string) string { return "A#" + account + "#L#" + list }

// ThreadInList is the key of the row that puts a thread in a list. A list's threads sort by the time of their last
// message.
func ThreadInList(account, list, thread string, lastAt time.Time) Item {
	return Item{
		PK: Text(ListPartition(account, list)), SK: Text(fmt.Sprintf("%015d#%s", lastAt.UnixMilli(), thread)),
	}
}

// MonthPartition is the partition key of the months of a list.
func MonthPartition(account, list string) string { return "A#" + account + "#MONTH#" + list }

// MonthKey is the key of the row with what one month of a list adds up to. Months are in UTC, whatever the account's
// time zone, so that a client and core agree on them.
func MonthKey(account, list string, at time.Time) Item {
	return Item{PK: Text(MonthPartition(account, list)), SK: Text(at.UTC().Format("2006-01"))}
}

// PrepKey is the key of the row that says which files were promised for a message.
func PrepKey(account, message string) Item {
	return Item{PK: Text("A#" + account + "#PREP"), SK: Text(message)}
}

// LogKey is the key of the row that says what one commit changed. IDs sort by time.
func LogKey(account, id string) Item {
	return Item{PK: Text("A#" + account + "#LOG"), SK: Text(id)}
}

// Number is a value that is a whole number.
func Number(n int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(n, 10)}
}

// Text is a value that is text.
func Text(s string) types.AttributeValue { return &types.AttributeValueMemberS{Value: s} }
