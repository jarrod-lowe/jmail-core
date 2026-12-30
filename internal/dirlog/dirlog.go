// Package dirlog keeps the numbered list of changes to the directory rows, which say who owns what. A
// restore of the table needs it: see "Backup, restore and export" in DATA-MODEL.md.
package dirlog

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	partition = "DIRLOG"
	lastSort  = "META"
	kept      = 90 * 24 * time.Hour
)

// Last is the number of the last change, or 0 if there has been none.
func Last(ctx context.Context, client *dynamodb.Client, table string) (int64, error) {
	reply, err := client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      &table,
		Key:            key(lastSort),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return 0, fmt.Errorf("read the number of the last change: %w", err)
	}
	if len(reply.Item) == 0 {
		return 0, nil
	}
	value, _ := reply.Item["seq"].(*types.AttributeValueMemberN)
	if value == nil {
		return 0, fmt.Errorf("the row with the number of the last change has no number")
	}
	return strconv.ParseInt(value.Value, 10, 64)
}

// Record gives the writes that record a change. They go in the same transaction as the change itself, which
// then fails if last is no longer the number of the last one. put has the rows that the change writes, whole,
// so that whoever applies it again needs to know nothing about them. deleted has the keys of the rows that it removes. No
// row may be in both, as DynamoDB takes each row only once in a transaction.
func Record(table string, last int64, at time.Time, put, deleted []rows.Item) []types.TransactWriteItem {
	next := number(last + 1)
	latest := &types.Put{TableName: &table, Item: key(lastSort)}
	latest.Item["seq"] = next
	if last == 0 {
		latest.ConditionExpression = aws.String("attribute_not_exists(PK)")
	} else {
		latest.ConditionExpression = aws.String("seq = :last")
		latest.ExpressionAttributeValues = rows.Item{":last": number(last)}
	}
	change := key(fmt.Sprintf("%012d", last+1))
	change["at"] = number(at.UnixMilli())
	change["put"] = list(put)
	if len(deleted) > 0 {
		change["delete"] = list(deleted)
	}
	change["ttl"] = number(at.Add(kept).Unix())
	return []types.TransactWriteItem{
		{Put: latest},
		{Put: &types.Put{TableName: &table, Item: change, ConditionExpression: aws.String("attribute_not_exists(PK)")}},
	}
}

func list(items []rows.Item) types.AttributeValue {
	values := make([]types.AttributeValue, len(items))
	for i, item := range items {
		values[i] = &types.AttributeValueMemberM{Value: item}
	}
	return &types.AttributeValueMemberL{Value: values}
}

func key(sort string) rows.Item {
	return rows.Item{rows.PK: rows.Text(partition), rows.SK: rows.Text(sort)}
}

func number(n int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(n, 10)}
}
