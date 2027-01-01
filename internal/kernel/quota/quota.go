// Package quota limits how often each person can use something in an account. Each use adds to a count of the current window of
// time, such as a clock hour. "Limits" in SECURITY.md has the limits that there are.
package quota

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// kept is how long a count stays after its window. Nothing reads it then.
const kept = 24 * time.Hour

// Limit is how often something can be used.
type Limit struct {
	Name   string // in the key of the row, so it has no # and never changes
	Most   int64  // uses in a window
	Window time.Duration
}

// Search is how often each person can search each account. "Limits" in SECURITY.md says why.
var Search = Limit{Name: "search", Most: 200, Window: time.Hour}

// Who is a person, as a login token names them, in an account.
type Who struct{ Account, Issuer, Subject string }

// window is when the window started that this time is in, and when it ends. Windows are counted from 1970, so those of an hour
// are clock hours in UTC.
func (l Limit) window(now time.Time) (start, end time.Time) {
	seconds := int64(l.Window / time.Second)
	start = time.Unix(now.Unix()/seconds*seconds, 0)
	return start, start.Add(l.Window)
}

// Key is the key of the row that counts this person's uses at this time.
func (l Limit) Key(who Who, now time.Time) rows.Item {
	start, _ := l.window(now)
	return rows.LimitKey(who.Account, l.Name, start, who.Issuer, who.Subject)
}

// Use counts a use. If the person has none left, it counts nothing, and wait is how long until the window ends, in whole
// seconds and never 0. Otherwise wait is 0. It is one conditional write, so many uses at once can't pass the limit.
func (l Limit) Use(ctx context.Context, client *dynamodb.Client, table string, who Who, now time.Time) (wait time.Duration, err error) {
	_, end := l.window(now)
	_, err = client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                &table,
		Key:                      l.Key(who, now),
		UpdateExpression:         aws.String("SET #ttl = :ttl ADD #count :one"),
		ConditionExpression:      aws.String("attribute_not_exists(#count) OR #count < :most"),
		ExpressionAttributeNames: map[string]string{"#ttl": rows.TTL, "#count": "count"},
		ExpressionAttributeValues: rows.Item{
			":ttl": rows.Number(end.Add(kept).Unix()), ":one": rows.Number(1), ":most": rows.Number(l.Most),
		},
	})
	if _, full := errors.AsType[*types.ConditionalCheckFailedException](err); full {
		return time.Duration(end.Unix()-now.Unix()) * time.Second, nil
	}
	if err != nil {
		return 0, fmt.Errorf("count a use of %s: %w", l.Name, err)
	}
	return 0, nil
}
