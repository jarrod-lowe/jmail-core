package rows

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
	"golang.org/x/sync/errgroup"
)

// MaxBatch is the most rows that ReadBatch can read, as DynamoDB says.
const MaxBatch = 100

// maxPuts is the most rows that DynamoDB writes in one batch, and putsAtOnce how many batches PutAll has under way.
const (
	maxPuts     = 25
	putsAtOnce  = 8
	readsAtOnce = 8 // batches, for ReadAll
)

const (
	batchTries = 5
	batchWait  = 20 * time.Millisecond // before the second try. It doubles each time
)

// ReadBatch reads these parts of up to 100 rows, in no order, or the whole rows if it gets no names. A row that isn't there is
// left out.
func ReadBatch(ctx context.Context, client *dynamodb.Client, table string, keys []Item, names []string) ([]Item, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	ask := types.KeysAndAttributes{Keys: keys, ConsistentRead: aws.Bool(true)}
	if len(names) > 0 {
		ask.ExpressionAttributeNames = map[string]string{}
		parts := make([]string, len(names))
		for i, name := range names { // some of the names are DynamoDB's own words
			parts[i] = "#n" + strconv.Itoa(i)
			ask.ExpressionAttributeNames[parts[i]] = name
		}
		ask.ProjectionExpression = aws.String(strings.Join(parts, ", "))
	}
	var found []Item
	left := map[string]types.KeysAndAttributes{table: ask}
	for try := range batchTries {
		if err := beforeTry(ctx, try); err != nil {
			return nil, err
		}
		reply, err := client.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{RequestItems: left})
		if err != nil {
			return nil, fmt.Errorf("read some rows: %w", err)
		}
		for _, some := range reply.Responses {
			found = append(found, some...)
		}
		if left = reply.UnprocessedKeys; len(left) == 0 {
			return found, nil
		}
	}
	return nil, errors.New("read some rows: DynamoDB kept leaving some out")
}

// ReadAll is ReadBatch for any number of rows. They aren't read together.
func ReadAll(ctx context.Context, client *dynamodb.Client, table string, keys []Item, names []string) ([]Item, error) {
	found := make([][]Item, (len(keys)+MaxBatch-1)/MaxBatch)
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(readsAtOnce)
	for i := range found {
		group.Go(func() (err error) {
			found[i], err = ReadBatch(ctx, client, table, keys[i*MaxBatch:min((i+1)*MaxBatch, len(keys))], names)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return slices.Concat(found...), nil
}

// PutAll writes whole rows, over any that are there, and with no conditions. No two can have the same key. They aren't
// written together, so after an error some are there and some aren't.
func PutAll(ctx context.Context, client *dynamodb.Client, table string, items []Item) error {
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(putsAtOnce)
	for some := range slices.Chunk(items, maxPuts) {
		group.Go(func() error { return putBatch(ctx, client, table, some) })
	}
	return group.Wait()
}

func putBatch(ctx context.Context, client *dynamodb.Client, table string, items []Item) error {
	left := make([]types.WriteRequest, len(items))
	for i, item := range items {
		left[i] = types.WriteRequest{PutRequest: &types.PutRequest{Item: item}}
	}
	for try := range batchTries {
		if err := beforeTry(ctx, try); err != nil {
			return err
		}
		reply, err := client.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{
			RequestItems: map[string][]types.WriteRequest{table: left},
		})
		if err != nil {
			return fmt.Errorf("write some rows: %w", err)
		}
		if left = reply.UnprocessedItems[table]; len(left) == 0 {
			return nil
		}
	}
	return errors.New("write some rows: DynamoDB kept leaving some out")
}

// beforeTry waits, unless it is the first try.
func beforeTry(ctx context.Context, try int) error {
	if try == 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(batchWait << (try - 1)):
		return nil
	}
}
