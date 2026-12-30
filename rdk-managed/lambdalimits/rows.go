package lambdalimits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
)

// This file is for a value that is one of the ids in the caller's own rows of a DynamoDB
// table. rdk emits it only to a project that has such a value, as only that project then needs
// the client of DynamoDB. So no other file of the package may use anything of it.

// maxIDs is the most ids that one caller can have. More is an error, and never a list with
// some of them left out.
const maxIDs = 1000

// Rows says where the ids of a caller are: in the sort keys of the rows with one partition
// key. The function reads them for each invocation, with its own credentials.
type Rows struct {
	// Table is the environment variable with the table's name.
	Table string
	// The table's own names for its keys, and for the time when a row expires.
	PartitionKey, SortKey, Expiry string
	// Partition is the partition key, with ${name} for a value of the caller. The rules for
	// what is beside one are those of a policy, so no two callers have the same key.
	Partition string
	// Values are those values. They have the names that Partition has, such as token.sub.
	Values []Value
	// Sort is how the sort key of such a row starts. The rest of the key is the id.
	Sort string
}

// Valid says what is wrong with the definition. rdk apply calls it.
func (r Rows) Valid() error {
	_, err := r.key()
	return err
}

// key takes the partition key apart, as a policy is.
func (r Rows) key() (*policy, error) {
	if strings.ContainsAny(r.Partition+r.Sort, wildcards) {
		return nil, errors.New("the keys of rows have a wildcard, which a query does not take for one")
	}
	if r.Sort == "" || !printable(r.Sort) || strings.Contains(r.Sort, "$") || letterOrDigit(r.Sort[len(r.Sort)-1:]) {
		return nil, fmt.Errorf("the start %q of the sort key has to end with a character that separates it from the id, such as #", r.Sort)
	}
	index := map[string]int{}
	for i, v := range r.Values {
		if v.name == "" || v.source == nil {
			return nil, errors.New("a value of the partition key has no name or no source")
		}
		if _, ok := v.source.(pathVariable); ok {
			return nil, fmt.Errorf("the value %q of the partition key is from the path, which does not say who the caller is", v.name)
		}
		index[v.name] = i
	}
	if len(index) == 0 || len(index) != len(r.Values) {
		return nil, errors.New("the partition key has no value of the caller, or has one twice, and has to be each caller's own")
	}
	key := &policy{separators: make([]string, len(r.Values))}
	used := make([]bool, len(r.Values))
	err := key.addText(r.Partition, index, used, func(string) (string, error) {
		return "", errors.New("a partition key has no variables of the environment")
	})
	if err != nil {
		return nil, fmt.Errorf("the partition key %q: %w", r.Partition, err)
	}
	if i := slices.Index(used, false); i >= 0 {
		return nil, fmt.Errorf("the partition key %q does not use the value %q", r.Partition, r.Values[i].name)
	}
	return key, nil
}

// CheckRows is what NewRowReader checks, but for what only a deployed function has.
func CheckRows[In any](rows Rows) error {
	if err := rows.Valid(); err != nil {
		return err
	}
	for _, v := range rows.Values {
		if err := v.source.check(reflect.TypeFor[In]()); err != nil {
			return fmt.Errorf("the value %q of the partition key: %w", v.name, err)
		}
	}
	return nil
}

// RowReader reads the ids of each caller.
type RowReader[In any] struct {
	// A pointer, as in a Limiter.
	reader *rowReader
}

type rowReader struct {
	rows       Rows
	table      string
	key        *policy
	separators string // what no id can have, from each limit that uses the ids
	client     *dynamodb.Client
	now        func() time.Time
}

// NewRowReader checks where the ids are. Call it once, after TakeCredentials.
func NewRowReader[In any](rows Rows) (*RowReader[In], error) {
	return newRowReader[In](rows, hidden.Load())
}

func newRowReader[In any](rows Rows, own *aws.Credentials, options ...func(*dynamodb.Options)) (*RowReader[In], error) {
	if err := CheckRows[In](rows); err != nil {
		return nil, err
	}
	if own == nil {
		return nil, errors.New("there are no credentials: main has to call TakeCredentials first")
	}
	region, table := os.Getenv("AWS_REGION"), os.Getenv(rows.Table)
	if region == "" || table == "" {
		return nil, fmt.Errorf("AWS_REGION or %s is not set", rows.Table)
	}
	key, err := rows.key()
	if err != nil {
		return nil, err
	}
	return &RowReader[In]{&rowReader{
		rows: rows, table: table, key: key, separators: rows.Sort[len(rows.Sort)-1:], now: time.Now,
		client: dynamodb.NewFromConfig(newCache(region, *own, nil).withCredentials(*own), options...),
	}}, nil
}

// IDs are the ids of one caller, for one invocation.
type IDs struct {
	// A function, as in a Caller.
	list func() []string
}

// List returns the ids, sorted. The slice is the caller's to change.
func (i *IDs) List() []string {
	if i == nil || i.list == nil {
		return nil
	}
	return slices.Clone(i.list())
}

// Read reads the caller's rows. A caller who has none gets no ids, and no error. The error is
// ErrRefused if the caller has no value that can be used in the partition key.
func (r *RowReader[In]) Read(ctx context.Context, in In) (*IDs, error) {
	ids, err := r.reader.read(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("the caller's rows: %w", err)
	}
	return &IDs{func() []string { return ids }}, nil
}

func (r *rowReader) read(ctx context.Context, in any) ([]string, error) {
	partition, err := r.partition(ctx, in)
	if err != nil {
		return nil, err
	}
	query := &dynamodb.QueryInput{
		TableName:              &r.table,
		ConsistentRead:         aws.Bool(true),
		KeyConditionExpression: aws.String("#partition = :partition AND begins_with(#sort, :start)"),
		// DynamoDB can keep a row for days after it expired.
		FilterExpression:     aws.String("attribute_not_exists(#expiry) OR #expiry > :now"),
		ProjectionExpression: aws.String("#sort"),
		ExpressionAttributeNames: map[string]string{
			"#partition": r.rows.PartitionKey, "#sort": r.rows.SortKey, "#expiry": r.rows.Expiry,
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":partition": &types.AttributeValueMemberS{Value: partition},
			":start":     &types.AttributeValueMemberS{Value: r.rows.Sort},
			":now":       &types.AttributeValueMemberN{Value: strconv.FormatInt(r.now().Unix(), 10)},
		},
	}
	ids := []string{}
	for {
		page, err := r.client.Query(ctx, query)
		if err != nil {
			return nil, queryError(ctx, err)
		}
		for _, row := range page.Items {
			sort, ok := row[r.rows.SortKey].(*types.AttributeValueMemberS)
			if !ok || !strings.HasPrefix(sort.Value, r.rows.Sort) {
				return nil, errors.New("dynamodb:Query: the answer has a row that was not asked for")
			}
			id := strings.TrimPrefix(sort.Value, r.rows.Sort)
			// One that cannot be a value is another kind of row, such as ACCT#1#NOTE.
			if (&policy{separators: []string{r.separators}}).check(0, id) == nil {
				ids = append(ids, id)
			}
		}
		if len(ids) > maxIDs {
			return nil, fmt.Errorf("the caller has more than %d ids, which is the most that rdk reads", maxIDs)
		}
		if len(page.LastEvaluatedKey) == 0 {
			slices.Sort(ids)
			return ids, nil
		}
		query.ExclusiveStartKey = page.LastEvaluatedKey
	}
}

// partition is the caller's partition key.
func (r *rowReader) partition(ctx context.Context, in any) (string, error) {
	values := make([]string, len(r.rows.Values))
	for i, v := range r.rows.Values {
		text, err := v.source.read(ctx, in)
		if err == nil {
			err = r.key.check(i, text)
		}
		if err != nil {
			return "", fmt.Errorf("value %q: %w", v.name, err)
		}
		values[i] = text
	}
	text, err := r.key.fill(values)
	if err != nil {
		return "", errors.New("the partition key is too long with the values filled in")
	}
	// What fill returns is the inside of a text in JSON.
	var key string
	if err := json.Unmarshal([]byte(`"`+text+`"`), &key); err != nil {
		return "", errors.New("the values cannot be a key")
	}
	return key, nil
}

// queryError says what went wrong, and leaves out AWS's own text, as stsError does.
func queryError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("dynamodb:Query: %w", ctx.Err())
	}
	status, request := 0, "none"
	if response, ok := errors.AsType[*awshttp.ResponseError](err); ok {
		status, request = response.HTTPStatusCode(), response.ServiceRequestID()
	}
	if api, ok := errors.AsType[smithy.APIError](err); ok {
		hint := ""
		if status == http.StatusForbidden || api.ErrorCode() == "AccessDeniedException" {
			hint = ": the function's connection to the table has to allow this"
		}
		return fmt.Errorf("dynamodb:Query: %s, status %d, request %s%s", api.ErrorCode(), status, request, hint)
	}
	// The network's errors hold the address, and not what was sent.
	if network, ok := errors.AsType[*url.Error](err); ok {
		return fmt.Errorf("dynamodb:Query: %s", network.Error())
	}
	if network, ok := errors.AsType[net.Error](err); ok {
		return fmt.Errorf("dynamodb:Query: %s", network.Error())
	}
	return fmt.Errorf("dynamodb:Query: there is no usable answer, status %d, request %s", status, request)
}

// RowID is a value that is one of the caller's ids. Only a limit from NewByRow can have it,
// and one of them. In any other, every caller is refused.
func RowID(name string) Value { return Value{name, rowID{}} }

type rowID struct{}

func (rowID) check(reflect.Type) error { return nil }

func (rowID) read(context.Context, any) (string, error) { return "", refused("no id is chosen") }

// known is a value that was read already.
type known string

func (known) check(reflect.Type) error { return nil }

func (k known) read(context.Context, any) (string, error) { return string(k), nil }

// RowLimiter makes the credentials of each caller, for one limit and one of the caller's ids.
type RowLimiter[In any] struct {
	limiter *limiter // as in a Limiter
	id      int      // which of the values is the id
}

// NewByRow is New for a limit with a RowID, whose ids the reader reads. Make every limit of a
// reader before it reads.
func NewByRow[In any](limit Limit, reader *RowReader[In]) (*RowLimiter[In], error) {
	return newByRow(limit, reader, hidden.Load())
}

func newByRow[In any](limit Limit, reader *RowReader[In], own *aws.Credentials, options ...func(*sts.Options)) (*RowLimiter[In], error) {
	l, err := newLimiter[In](limit, own, options...)
	if err != nil {
		return nil, err
	}
	id := -1
	for i, v := range limit.Values {
		if _, ok := v.source.(rowID); !ok {
			continue
		}
		if id >= 0 {
			return nil, fmt.Errorf("limit %q: it has two values from rows", limit.Name)
		}
		id = i
	}
	if id < 0 || reader == nil || reader.reader == nil {
		return nil, fmt.Errorf("limit %q: it has no value from rows, or no rows", limit.Name)
	}
	reader.reader.separators += l.limiter.policy.separators[id]
	return &RowLimiter[In]{l.limiter, id}, nil
}

// RowCaller is a Caller who has yet to say which id.
type RowCaller struct {
	config func(ctx context.Context, id string) (aws.Config, error) // as in a Caller
}

// Read reads the caller's other values from the input, and checks them, as Limiter.Read does.
// The ids have to be those of the same invocation.
func (l *RowLimiter[In]) Read(ctx context.Context, in In, ids *IDs) (*RowCaller, error) {
	fail := func(err error) error { return fmt.Errorf("limit %q: %w", l.limiter.name, err) }
	// The other values are kept as they are now: the handler has the same input, and can change
	// what a pointer or a map in it holds.
	caller := *l.limiter
	caller.values = slices.Clone(caller.values)
	var absent error
	for i, v := range caller.values {
		if i == l.id {
			continue
		}
		text, err := v.source.read(ctx, in)
		if _, ok := errors.AsType[*noVariableError](err); ok {
			absent = fail(fmt.Errorf("value %q: %w", v.name, err))
			continue
		}
		if err == nil {
			err = caller.policy.check(i, text)
		}
		if err != nil {
			return nil, fail(fmt.Errorf("value %q: %w", v.name, err))
		}
		caller.values[i].source = known(text)
	}
	own := ids.List()
	return &RowCaller{func(ctx context.Context, id string) (aws.Config, error) {
		if absent != nil {
			return aws.Config{}, absent
		}
		if !slices.Contains(own, id) {
			return aws.Config{}, fail(refused("the id is in none of the caller's rows"))
		}
		// A copy, as the handler can ask for several ids at once. All share the cache, whose keys
		// have the id.
		one := caller
		one.values = slices.Clone(caller.values)
		one.values[l.id].source = known(id)
		key, policy, err := one.read(ctx, nil)
		if err != nil {
			return aws.Config{}, fail(err)
		}
		cfg, err := l.limiter.config(ctx, key, policy)
		if err != nil {
			return aws.Config{}, fail(err)
		}
		return cfg, nil
	}}, nil
}

// Config is Caller.Config for one of the caller's ids. The error is ErrRefused if the id is
// not in the caller's rows.
func (c *RowCaller) Config(ctx context.Context, id string) (aws.Config, error) {
	if c == nil || c.config == nil {
		return aws.Config{}, errors.New("there is no caller: only Read makes one")
	}
	return c.config(ctx, id)
}
