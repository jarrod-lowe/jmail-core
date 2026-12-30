// Package registry keeps the manifest that each type of message registered with. It is the only package that reads or
// writes the rows about that. "Registration" in TYPE-CONTRACT.md describes it.
package registry

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// The errors for a type.
var (
	ErrNotRegistered   = errors.New("the type isn't registered")
	ErrAudienceChanged = errors.New("the type is registered with another audience")
)

const (
	// partition has every type's row, by the type's name.
	partition = "MODULES"
	// manifest is the whole manifest, as JSON.
	manifest = "manifest"
	// audience is the manifest's own, where a condition can see it.
	audience = "audience"
)

func key(name string) rows.Item {
	return rows.Item{rows.PK: rows.Text(partition), rows.SK: rows.Text(name)}
}

// Write keeps a type's manifest, in place of the one that is there. The manifest must have come through
// contract.ParseManifest. It changes nothing, and fails with ErrAudienceChanged, if the audience isn't that of the one
// that is there.
func Write(ctx context.Context, client *dynamodb.Client, table string, m contract.Manifest) error {
	data, err := json.Marshal(m, json.Deterministic(true))
	if err != nil {
		return errors.New("write a manifest as JSON") // the cause could have a value in it
	}
	item := key(m.Type)
	item[manifest], item[audience] = rows.Text(string(data)), rows.Text(string(m.Audience))
	// The condition is a part of the write, so of two first manifests at once with different audiences, one fails.
	_, err = client.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: &table, Item: item,
		ConditionExpression:       aws.String("attribute_not_exists(PK) OR #audience = :audience"),
		ExpressionAttributeNames:  map[string]string{"#audience": audience},
		ExpressionAttributeValues: rows.Item{":audience": item[audience]},
	})
	if _, changed := errors.AsType[*types.ConditionalCheckFailedException](err); changed {
		return ErrAudienceChanged
	}
	if err != nil {
		return fmt.Errorf("write a manifest: %w", err)
	}
	return nil
}

// Read gives the manifest that a type registered with last, or fails with ErrNotRegistered. It doesn't check it again,
// as contract's rules may have become stricter since.
func Read(ctx context.Context, client *dynamodb.Client, table, name string) (contract.Manifest, error) {
	reply, err := client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &table, Key: key(name), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return contract.Manifest{}, fmt.Errorf("read a manifest: %w", err)
	}
	if len(reply.Item) == 0 {
		return contract.Manifest{}, ErrNotRegistered
	}
	return parse(reply.Item)
}

// ReadAll gives the manifests that all the types registered with last, in the order of the types' names. It leaves out one
// that can't be read, and logs whose it is, so that one bad row doesn't take away every type.
func ReadAll(ctx context.Context, client *dynamodb.Client, table string) ([]contract.Manifest, error) {
	pages := dynamodb.NewQueryPaginator(client, &dynamodb.QueryInput{
		TableName: &table, ConsistentRead: aws.Bool(true),
		KeyConditionExpression:    aws.String(rows.PK + " = :pk"),
		ExpressionAttributeValues: rows.Item{":pk": rows.Text(partition)},
	})
	var all []contract.Manifest
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("read the manifests: %w", err)
		}
		for _, item := range page.Items {
			var name string
			if sort, ok := item[rows.SK].(*types.AttributeValueMemberS); ok {
				name = sort.Value
			}
			m, err := parse(item)
			if err != nil || m.Type != name {
				slog.ErrorContext(ctx, "a stored manifest can't be read", "type", name)
				continue
			}
			all = append(all, m)
		}
	}
	return all, nil
}

// parse reads what Write wrote.
func parse(item rows.Item) (contract.Manifest, error) {
	data, _ := item[manifest].(*types.AttributeValueMemberS)
	var m contract.Manifest
	if data == nil || json.Unmarshal([]byte(data.Value), &m) != nil {
		return contract.Manifest{}, errors.New("a stored manifest can't be read")
	}
	return m, nil
}
