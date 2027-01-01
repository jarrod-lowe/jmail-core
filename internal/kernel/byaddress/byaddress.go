// Package byaddress keeps which messages are to or from each address, in rows of their own. Each address in a message's
// envelope has one row for it.
//
// Intake writes the rows before it stores the message, and not in the same transaction, as a message can have 1,000
// addresses. So there can be rows of a message that was never stored, or of another delivery that came at once with the one
// that stored it. Each row says which envelope it is of, and Read leaves out those of any but the message's own.
//
// No error of this package has an address in it, so they can be logged.
package byaddress

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// The names in a row.
const (
	roles   = "roles"   // each that the address has in the message, once
	vectors = "vectors" // how many the message has in the search index, as in its own row
)

const (
	pageSize   = 50
	maxQueries = 10 // for one page, as an address can have very many messages to it and none from it
)

// Rows are those of a message, one for each address in its envelope. Whoever removes a message for good makes them again
// from each envelope that was stored with it, for their keys. Those don't go by the number of vectors. The name is the one
// that the envelope is stored under.
func Rows(account, message, name string, e contract.Envelope, count int64) []rows.Item {
	var order []contract.Address
	has := map[contract.Address][]types.AttributeValue{}
	for _, p := range e.Participants {
		role := rows.Text(string(p.Role))
		had, ok := has[p.Address]
		if !ok {
			order = append(order, p.Address)
		}
		if !slices.ContainsFunc(had, func(v types.AttributeValue) bool { return text(v) == string(p.Role) }) {
			has[p.Address] = append(had, role)
		}
	}
	items := make([]rows.Item, len(order))
	for i, address := range order {
		items[i] = rows.Item{
			rows.PK: rows.Text(rows.AddressPartition(account, address.Kind, address.Value)),
			rows.SK: rows.Text(rows.Position(e.SortAt, message) + "#" + hashIn(name)),
			roles:   &types.AttributeValueMemberL{Value: has[address]},
			vectors: rows.Number(count),
		}
	}
	return items
}

// hashIn gives the hash at the end of the name of a stored envelope.
func hashIn(name string) string { return name[strings.LastIndex(name, "-")+1:] }

// Add writes the rows of a message. To do it again changes nothing. After an error, some may be there.
func Add(ctx context.Context, client *dynamodb.Client, table, account, message, name string, e contract.Envelope, count int64) error {
	if err := rows.PutAll(ctx, client, table, Rows(account, message, name, e, count)); err != nil {
		return without("say which addresses a message has", err)
	}
	return nil
}

// Page is some messages of an address, one after the other.
type Page struct {
	Messages []Message
	More     bool      // there may be older ones
	Next     string    // the cursor of the page with those, if there may be
	NextAt   time.Time // and they are of this time or before
}

// Message is a message to or from an address.
type Message struct {
	ID      string
	Thread  string
	At      time.Time
	Roles   []contract.Role // those that the address has in it
	Vectors int64

	envelope string // the hash of the one that the row is of
}

// Read reads a page of an address's messages, the newest first: the first page, or with a cursor the one that it is for. With
// onlyFrom, it gives those that say they are from the address, which a forged one does too.
//
// A page can have fewer messages than it might, or even none, and still not be the last, so go by More.
func Read(ctx context.Context, client *dynamodb.Client, table, account string, of contract.Address, onlyFrom bool, before string) (Page, error) {
	found, next, err := find(ctx, client, table, rows.AddressPartition(account, of.Kind, of.Value), onlyFrom, strings.ReplaceAll(before, "-", "#"))
	if err != nil {
		return Page{}, err
	}
	page := Page{More: next != "", Next: strings.ReplaceAll(next, "#", "-")} // with no # in it, a URL can have it as it is
	if page.More {
		if page.NextAt, err = timeIn(next); err != nil {
			return Page{}, err
		}
	}
	var keys []rows.Item
	asked := map[string]bool{}
	for _, m := range found {
		if !asked[m.ID] { // DynamoDB takes each key once
			asked[m.ID] = true
			keys = append(keys, rows.MessageKey(account, m.ID))
		}
	}
	stored, err := rows.ReadBatch(ctx, client, table, keys, []string{rows.PK, "thread", "envelope"})
	if err != nil {
		return Page{}, without("the messages of an address", err)
	}
	byID := make(map[string]rows.Item, len(stored))
	for _, row := range stored {
		byID[strings.TrimPrefix(text(row[rows.PK]), rows.MessagePartition(account, ""))] = row
	}
	for _, m := range found {
		if row := byID[m.ID]; row != nil && hashIn(text(row["envelope"])) == m.envelope {
			m.Thread = text(row["thread"])
			page.Messages = append(page.Messages, m)
		}
	}
	return page, nil
}

// Before is the cursor of the page with the newest messages from before a time, which isn't before 1970.
func Before(at time.Time) string { return timeOf(at) }

// timeOf is how a position starts, and it comes just before the first position of its time.
func timeOf(at time.Time) string { return strings.TrimSuffix(rows.Position(at, ""), "#") }

// Count is how many vectors a message has that is from an address.
type Count struct {
	At      time.Time
	Vectors int64
}

// Counts gives those of the messages that say they are from an address and are in this time, the newest first. No since or
// before is no limit, and neither is before 1970. It stops when there are more vectors than enough, and some time sooner, as
// with very many messages to the address. Then back is when its count starts: it has every message from then on, and there may
// be older ones. Otherwise back is zero.
//
// It doesn't look at the messages, so it may count some that were never stored, and some twice.
func Counts(
	ctx context.Context, client *dynamodb.Client, table, account string, of contract.Address, since, before time.Time, enough int64,
) (found []Count, back time.Time, err error) {
	from, to := "0", ":" // around all digits
	if !since.IsZero() {
		from = timeOf(since)
	}
	if !before.IsZero() {
		to = timeOf(before)
	}
	ask := &dynamodb.QueryInput{
		TableName: &table, KeyConditionExpression: aws.String(rows.PK + " = :pk AND " + rows.SK + " BETWEEN :from AND :to"),
		ExpressionAttributeValues: rows.Item{
			":pk": rows.Text(rows.AddressPartition(account, of.Kind, of.Value)), ":from": rows.Text(from), ":to": rows.Text(to),
		},
		ScanIndexForward: aws.Bool(false), ConsistentRead: aws.Bool(true),
	}
	var total int64
	var last time.Time
	for range maxQueries {
		reply, err := client.Query(ctx, ask)
		if err != nil {
			return nil, time.Time{}, without("count what is from an address", err)
		}
		for _, row := range reply.Items {
			m, err := messageOf(row)
			if err != nil {
				return nil, time.Time{}, err
			}
			if total > enough && m.At.Unix() != last.Unix() { // a second is counted whole, or not at all
				return found, last.Truncate(time.Second), nil
			}
			if last = m.At; slices.Contains(m.Roles, contract.RoleFrom) {
				found, total = append(found, Count{m.At, m.Vectors}), total+m.Vectors
			}
		}
		if len(reply.LastEvaluatedKey) == 0 {
			return found, time.Time{}, nil
		}
		ask.ExclusiveStartKey = reply.LastEvaluatedKey
	}
	return found, last.Truncate(time.Second).Add(time.Second), nil // there may be more of that second
}

// find gives up to a page of what the rows of a partition say, and the position to go on from if there may be more.
func find(ctx context.Context, client *dynamodb.Client, table, partition string, onlyFrom bool, before string) (found []Message, next string, err error) {
	for range maxQueries {
		condition, values := rows.PK+" = :pk", rows.Item{":pk": rows.Text(partition)}
		if before != "" {
			condition += " AND " + rows.SK + " < :before"
			values[":before"] = rows.Text(before)
		}
		ask := &dynamodb.QueryInput{
			TableName: &table, KeyConditionExpression: &condition, ExpressionAttributeValues: values,
			ScanIndexForward: aws.Bool(false), ConsistentRead: aws.Bool(true),
		}
		if !onlyFrom { // otherwise nobody knows how many it takes, and it is as many as fit in a reply
			ask.Limit = aws.Int32(pageSize + 1) // one more, to know whether there are more
		}
		reply, err := client.Query(ctx, ask)
		if err != nil {
			return nil, "", without("read which messages an address has", err)
		}
		for _, row := range reply.Items {
			m, err := messageOf(row)
			if err != nil {
				return nil, "", err
			}
			if onlyFrom && !slices.Contains(m.Roles, contract.RoleFrom) {
				before = text(row[rows.SK])
				continue
			}
			if len(found) == pageSize {
				return found, before, nil
			}
			found, before = append(found, m), text(row[rows.SK])
		}
		if len(reply.LastEvaluatedKey) == 0 {
			return found, "", nil
		}
	}
	return found, before, nil
}

// timeIn is the time at the start of a position.
func timeIn(position string) (time.Time, error) {
	at, _, _ := strings.Cut(position, "#")
	ms, err := strconv.ParseInt(at, 10, 64)
	if err != nil {
		return time.Time{}, errors.New("a row of an address has no time")
	}
	return time.UnixMilli(ms).UTC(), nil
}

func messageOf(row rows.Item) (Message, error) {
	_, rest, _ := strings.Cut(text(row[rows.SK]), "#")
	id, envelope, _ := strings.Cut(rest, "#")
	at, err := timeIn(text(row[rows.SK]))
	count, _ := row[vectors].(*types.AttributeValueMemberN)
	list, _ := row[roles].(*types.AttributeValueMemberL)
	if err != nil || id == "" || envelope == "" || count == nil || list == nil {
		return Message{}, errors.New("a row of an address can't be read")
	}
	m := Message{ID: id, At: at, envelope: envelope}
	if m.Vectors, err = strconv.ParseInt(count.Value, 10, 64); err != nil {
		return Message{}, errors.New("a row of an address has no number of vectors")
	}
	for _, role := range list.Value {
		m.Roles = append(m.Roles, contract.Role(text(role)))
	}
	return m, nil
}

// without leaves out the text of AWS's answer, which can have a key in it, and keeps its code.
func without(doing string, err error) error {
	if refused, ok := errors.AsType[smithy.APIError](err); ok {
		return fmt.Errorf("%s: AWS answered %s", doing, refused.ErrorCode())
	}
	return fmt.Errorf("%s: %w", doing, err)
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}
