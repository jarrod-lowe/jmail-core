package searchindex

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

// The names in the row that says what of a message is indexed.
const (
	markVersion = "index"       // the version of the index, such as v1
	markMadeAt  = "indexMadeAt" // when that index was made, as one that is made again is empty. In milliseconds since 1970
	markAt      = "at"          // when the message was indexed, in the same
	markVectors = "vectors"     // how many it has
	markContent = "content"     // the version of the message's content
)

// Marked says whether this version of a message's content is marked as being in this index, and not in an older one. A mark that
// names no version, as marks once did, is for a message that was never changed.
func Marked(
	ctx context.Context, client *dynamodb.Client, table, account, message, content string, changed bool, index Index,
) (bool, error) {
	reply, err := client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &table, Key: rows.IndexedKey(account, message), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return false, fmt.Errorf("read whether a message is indexed: %w", codeOf(err))
	}
	marked, _ := reply.Item[markVersion].(*types.AttributeValueMemberS)
	madeAt, _ := reply.Item[markMadeAt].(*types.AttributeValueMemberN)
	of, _ := reply.Item[markContent].(*types.AttributeValueMemberS)
	if of == nil && changed || of != nil && of.Value != content {
		return false, nil
	}
	return marked != nil && madeAt != nil &&
		marked.Value == version && madeAt.Value == strconv.FormatInt(index.MadeAt.UnixMilli(), 10), nil
}

// Mark says that this version of a message's content is in this index now, with so many vectors. It comes after Put, so a message
// with a mark is always there.
func Mark(
	ctx context.Context, client *dynamodb.Client, table, account, message, content string, index Index, vectors int, now time.Time,
) error {
	row := rows.IndexedKey(account, message)
	row[markVersion], row[markMadeAt] = rows.Text(version), rows.Number(index.MadeAt.UnixMilli())
	row[markAt], row[markVectors] = rows.Number(now.UnixMilli()), rows.Number(int64(vectors))
	row[markContent] = rows.Text(content)
	if _, err := client.PutItem(ctx, &dynamodb.PutItemInput{TableName: &table, Item: row}); err != nil {
		return fmt.Errorf("mark a message as indexed: %w", codeOf(err))
	}
	return nil
}
