package rows

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// MaxBatch is the most rows that ReadBatch can read, as DynamoDB says.
const MaxBatch = 100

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
		if try > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(batchWait << (try - 1)):
			}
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
