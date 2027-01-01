// Package rows has the keys of the rows that core reads so far, as "Keys" in DATA-MODEL.md gives them,
// and reads and writes them. What a caller may reach is up to the client's credentials.
package rows

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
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

// Settings are an account's own.
type Settings struct {
	Name     string // what it is called, to tell it from the user's others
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
	item["name"], item["language"] = Text(s.Name), Text(s.Language)
	return item
}

// ErrNoSettings is the error for an account that has no row with settings.
var ErrNoSettings = errors.New("the account has no settings")

// ReadSettings reads an account's settings. An account from before accounts had names, which only made-up ones are, has
// its ID as its name.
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
	settings := Settings{Name: account, Language: language.Value}
	if name, ok := reply.Item["name"].(*types.AttributeValueMemberS); ok && name.Value != "" {
		settings.Name = name.Value
	}
	return settings, nil
}

// LimitKey is the key of the row that counts how often a login used something in one window of time. The login is hashed, as
// an issuer can have a # in it, and nothing bounds the length of the two.
func LimitKey(account, limit string, window time.Time, issuer, subject string) Item {
	hash := sha256.Sum256(fmt.Appendf(nil, "%d#%s#%s", len(issuer), issuer, subject))
	sort := fmt.Sprintf("LIMIT#%s#%d#%s", limit, window.Unix(), hex.EncodeToString(hash[:]))
	return Item{PK: Text(StatePartition(account)), SK: Text(sort)}
}

// MessagePartition is the partition key of a message's own rows.
func MessagePartition(account, message string) string { return "A#" + account + "#M#" + message }

// MessageKey is the key of the row with a message, which every message has.
func MessageKey(account, message string) Item {
	return Item{PK: Text(MessagePartition(account, message)), SK: Text("META")}
}

// IndexedKey is the key of the row that says what of a message is in the search index.
func IndexedKey(account, message string) Item {
	return Item{PK: Text(MessagePartition(account, message)), SK: Text("INDEX")}
}

// Position is where a message comes among others: by its time, and then by its ID. Text sorts it, as 15 digits are enough
// until after the year 9999. The time isn't before 1970.
func Position(at time.Time, message string) string {
	return fmt.Sprintf("%015d#%s", at.UnixMilli(), message)
}

// Cursor is a position, of a message or of a thread in a list, as a client gives it back for what comes after it. It has
// no character that a URL would have to escape.
func Cursor(position string) string { return strings.Replace(position, "#", "-", 1) }

// FromCursor is the position that a cursor was made from. It only says where in a partition to go on, so whoever makes one
// up reaches nothing more.
func FromCursor(cursor string) string { return strings.Replace(cursor, "-", "#", 1) }

// InThread is what the sort key of each message in a thread starts with, before its position.
const InThread = "M#"

// MessageInThread is the key of the row that puts a message in a thread.
func MessageInThread(account, thread, message string, at time.Time) Item {
	return Item{PK: Text(ThreadPartition(account, thread)), SK: Text(InThread + Position(at, message))}
}

// ThreadPartition is the partition key of a thread's rows.
func ThreadPartition(account, thread string) string { return "A#" + account + "#T#" + thread }

// ThreadKey is the key of the row with a thread, which every thread has.
func ThreadKey(account, thread string) Item {
	return Item{PK: Text(ThreadPartition(account, thread)), SK: Text("META")}
}

// StrongKey is the key of the row that says which thread a type's own key leads to. Nothing else has that key, so it
// leads to one thread. It is hashed, as it can be longer than DynamoDB takes.
func StrongKey(account, kind, key string) Item { return hashedKey(account, kind, "strong", key) }

// WeakKey is the same for a key that unrelated threads may share, so it leads to several. A strong key is never taken for
// a weak one, whatever is in them.
func WeakKey(account, kind, key string) Item { return hashedKey(account, kind, "weak", key) }

func hashedKey(account, kind, strength, key string) Item {
	hash := sha256.Sum256([]byte(strength + ":" + key))
	return Item{PK: Text("A#" + account + "#K#" + kind + "#" + hex.EncodeToString(hash[:])), SK: Text("META")}
}

// OwnPartition is the partition key of the addresses that an account holds. A sort key is the kind, a #, and the address.
func OwnPartition(account string) string { return "A#" + account + "#OWN" }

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

// VectorsPartition is the partition key of how many vectors an account's messages have, by day.
func VectorsPartition(account string) string { return "A#" + account + "#VEC" }

// VectorsKey is the key of the row with how many vectors the messages of a day have. A message's day is that of its time, in
// UTC.
func VectorsKey(account string, at time.Time) Item {
	return Item{PK: Text(VectorsPartition(account)), SK: Text(at.UTC().Format(time.DateOnly))}
}

// DuePartition is the partition key of the timers of an account's threads.
func DuePartition(account string) string { return "A#" + account + "#DUE" }

// DueAt is what the sort key of a timer starts with, before the Position of its thread at the time when it comes.
const DueAt = "at#"

// DueKey is the key of the row that says when a thread's timer comes. They sort by that time, which can't be before 1970.
func DueKey(account string, at time.Time, thread string) Item {
	return Item{PK: Text(DuePartition(account)), SK: Text(DueAt + Position(at, thread))}
}

// LabelsPartition is the partition key of the labels that an account made.
func LabelsPartition(account string) string { return "A#" + account + "#LABELS" }

// LabelsKey is the key of the row that every change to an account's labels writes, so that two changes at once conflict. It
// has nothing else in it.
func LabelsKey(account string) Item {
	return Item{PK: Text(LabelsPartition(account)), SK: Text("META")}
}

// LabelKey is the key of the row with a label.
func LabelKey(account, label string) Item {
	return Item{PK: Text(LabelsPartition(account)), SK: Text(label)}
}

// ContactsPartition is the partition key of the contacts that somebody added to an account.
func ContactsPartition(account string) string { return "A#" + account + "#CONTACTS" }

// ContactsKey is the key of the row that says how many contacts an account has. Every change to them writes it, so that two
// changes at once conflict.
func ContactsKey(account string) Item {
	return Item{PK: Text(ContactsPartition(account)), SK: Text("META")}
}

// ContactKey is the key of the row with a contact.
func ContactKey(account, contact string) Item {
	return Item{PK: Text(ContactsPartition(account)), SK: Text(contact)}
}

// ContactAddressKey is the key of the row that says which contact has an address. A contact has no address that is too long
// for a key.
func ContactAddressKey(account, kind, value string) Item {
	return Item{PK: Text("A#" + account + "#CA#" + kind + "#" + value), SK: Text("META")}
}

// RulesPartition is the partition key of an account's rules.
func RulesPartition(account string) string { return "A#" + account + "#RULES" }

// RulesKey is the key of the row with the order of an account's rules. Every change to them writes it, so that two changes at
// once conflict. There is none until the account has its rules.
func RulesKey(account string) Item {
	return Item{PK: Text(RulesPartition(account)), SK: Text("META")}
}

// RuleKey is the key of the row with a rule. Its ID is in small letters, so it is never META.
func RuleKey(account, rule string) Item {
	return Item{PK: Text(RulesPartition(account)), SK: Text(rule)}
}

// longAddress is the most bytes of an address that a key has as they are. DynamoDB takes 2,048 for the whole key.
const longAddress = 1024

// AddressPartition is the partition key of the messages to and from an address. Their sort keys are
// their positions, a # and the hash of the envelope. A very long address is hashed. No kind has a colon in it, so nobody can
// make up another address with the same key.
func AddressPartition(account, kind, value string) string {
	if len(value) > longAddress {
		hash := sha256.Sum256([]byte(value))
		kind, value = kind+":sha256", hex.EncodeToString(hash[:])
	}
	return "A#" + account + "#AD#" + kind + "#" + value
}

// PrepKey is the key of the row that says which files were promised for a message.
func PrepKey(account, message string) Item {
	return Item{PK: Text("A#" + account + "#PREP"), SK: Text(message)}
}

// RequestKey is the key of the row that remembers a request that changed something, by the key that the client gave it.
func RequestKey(account, key string) Item {
	return Item{PK: Text("A#" + account + "#IDEM"), SK: Text(key)}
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
