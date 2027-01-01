package dynamotest

import (
	"encoding/json"
	"fmt"
	"math/big"
	"math/rand/v2"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Table is a stand-in for DynamoDB that keeps rows. It has one table, whatever name it is asked for. It knows
// GetItem, BatchGetItem, Query, PutItem, UpdateItem, BatchWriteItem (to put rows), TransactWriteItems and Scan (for tests to look at everything), and only the
// expressions that core sends: the test fails if it gets any other.
type Table struct {
	*Server
	t      testing.TB
	faults Faults
	mu     sync.Mutex
	rows   map[string]row
	done   map[string]Request // the transactions that went through, by their token
}

// Faults are how often, from 0 to 1, something goes wrong that can go wrong in AWS.
type Faults struct {
	Conflict  float64 // a transaction is refused because another has the same row
	LostReply float64 // a transaction goes through, and the connection breaks before the reply
}

type row = map[string]any // as in DynamoDB's JSON

// NewTable starts a stand-in with no rows.
func NewTable(t testing.TB, faults Faults) *Table {
	t.Helper()
	table := &Table{t: t, faults: faults, rows: map[string]row{}, done: map[string]Request{}}
	table.Server = New(t, table.Answer)
	return table
}

// Answer is the table's own answer to a request, for a test that changes some of them.
func (t *Table) Answer(r Request) (int, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch r.Operation {
	case "GetItem":
		if r.Body["ConsistentRead"] != true {
			return t.unknown("a read that isn't strongly consistent")
		}
		if item, ok := t.rows[keyOf(r.Body["Key"])]; ok {
			return reply(row{"Item": item})
		}
		return reply(row{})
	case "BatchGetItem":
		return t.batch(r)
	case "Query":
		return t.query(r)
	case "PutItem":
		item := r.Body["Item"].(row)
		ok, known := condition(r.Body, t.rows[keyOf(item)])
		if !known {
			return t.unknown(fmt.Sprintf("the condition %v", r.Body["ConditionExpression"]))
		}
		if !ok {
			return refuse("ConditionalCheckFailedException", nil)
		}
		t.rows[keyOf(item)] = item
		return reply(row{})
	case "UpdateItem":
		key := keyOf(r.Body["Key"])
		ok, known := condition(r.Body, t.rows[key])
		if !known {
			return t.unknown(fmt.Sprintf("the condition %v", r.Body["ConditionExpression"]))
		}
		if !ok {
			return refuse("ConditionalCheckFailedException", nil)
		}
		updated, known := update(r.Body, t.rows[key])
		if !known {
			return t.unknown(fmt.Sprintf("the update %v", r.Body["UpdateExpression"]))
		}
		t.rows[key] = updated
		return reply(row{})
	case "BatchWriteItem":
		return t.putBatch(r)
	case "Scan":
		items := []row{}
		for _, item := range t.rows {
			items = append(items, item)
		}
		return reply(row{"Items": items, "Count": len(items), "ScannedCount": len(items)})
	case "TransactWriteItems":
		return t.transact(r)
	}
	return t.unknown(r.Operation)
}

// batch answers a read of rows from one table, in no useful order.
func (t *Table) batch(r Request) (int, string) {
	found := row{}
	for table, v := range r.Body["RequestItems"].(row) {
		ask := v.(row)
		if ask["ConsistentRead"] != true {
			return t.unknown("a read that isn't strongly consistent")
		}
		items := []row{}
		asked := map[string]bool{}
		for _, key := range ask["Keys"].([]any) {
			if asked[keyOf(key)] { // DynamoDB takes each key once
				return refuse("ValidationException", nil)
			}
			asked[keyOf(key)] = true
			item, ok := t.rows[keyOf(key)]
			if !ok {
				continue
			}
			projection, _ := ask["ProjectionExpression"].(string)
			names, _ := ask["ExpressionAttributeNames"].(row)
			if projection == "" {
				items = append(items, item)
				continue
			}
			part := row{}
			for name := range strings.SplitSeq(projection, ", ") {
				full, ok := names[name].(string)
				if !ok {
					return t.unknown("a name in a read that isn't a placeholder")
				}
				if value, ok := item[full]; ok {
					part[full] = value
				}
			}
			items = append(items, part)
		}
		found[table] = items
	}
	return reply(row{"Responses": found, "UnprocessedKeys": row{}})
}

// putBatch answers a write of whole rows to one table.
func (t *Table) putBatch(r Request) (int, string) {
	for _, v := range r.Body["RequestItems"].(row) {
		writes := v.([]any)
		keys := map[string]bool{}
		items := make([]row, len(writes))
		for i, write := range writes {
			put, ok := write.(row)["PutRequest"].(row)
			if !ok {
				return t.unknown("a write in a batch that isn't a put")
			}
			items[i] = put["Item"].(row)
			keys[keyOf(items[i])] = true
			if pk := items[i]["PK"].(row)["S"].(string); len(pk) > 2048 {
				return refuse("ValidationException", nil)
			}
		}
		if len(writes) == 0 || len(writes) > 25 || len(keys) < len(writes) {
			return refuse("ValidationException", nil)
		}
		for _, item := range items {
			t.rows[keyOf(item)] = item
		}
	}
	return reply(row{"UnprocessedItems": row{}})
}

// query answers a read of one partition, in order, up to the limit if there is one.
func (t *Table) query(r Request) (int, string) {
	values, _ := r.Body["ExpressionAttributeValues"].(row)
	from, to, before, inRange := "", "", "", false
	switch r.Body["KeyConditionExpression"] {
	case "PK = :pk":
	case "PK = :pk AND SK BETWEEN :from AND :to":
		from, to, inRange = values[":from"].(row)["S"].(string), values[":to"].(row)["S"].(string), true
	case "PK = :pk AND SK < :before":
		before = values[":before"].(row)["S"].(string)
	default:
		return t.unknown(fmt.Sprintf("the query %v", r.Body))
	}
	if r.Body["ConsistentRead"] != true || !inRange && before == "" && len(values) != 1 || r.Body["FilterExpression"] != nil {
		return t.unknown(fmt.Sprintf("the query %v", r.Body))
	}
	if inRange && from > to {
		return refuse("ValidationException", nil)
	}
	items := []row{}
	for _, item := range t.rows {
		sort := item["SK"].(row)["S"].(string)
		if reflect.DeepEqual(item["PK"], values[":pk"]) && (!inRange || from <= sort && sort <= to) && (before == "" || sort < before) {
			items = append(items, item)
		}
	}
	slices.SortFunc(items, func(a, b row) int { return strings.Compare(keyOf(a), keyOf(b)) })
	if r.Body["ScanIndexForward"] == false {
		slices.Reverse(items)
	}
	if start := r.Body["ExclusiveStartKey"]; start != nil {
		// That row may have been removed since.
		items = slices.DeleteFunc(items, func(item row) bool {
			order := strings.Compare(keyOf(item), keyOf(start))
			return order == 0 || (order < 0) == (r.Body["ScanIndexForward"] != false)
		})
	}
	answer := row{}
	if limit, ok := r.Body["Limit"].(float64); ok && len(items) >= int(limit) {
		items = items[:int(limit)]
		last := items[len(items)-1]
		answer["LastEvaluatedKey"] = row{"PK": last["PK"], "SK": last["SK"]}
	}
	answer["Items"], answer["Count"] = items, len(items)
	return reply(answer)
}

func (t *Table) transact(r Request) (int, string) {
	token, _ := r.Body["ClientRequestToken"].(string)
	if token == "" {
		return t.unknown("a transaction with no token")
	}
	if before, ok := t.done[token]; ok {
		if !reflect.DeepEqual(before, r) {
			return refuse("IdempotentParameterMismatchException", nil)
		}
		return reply(row{})
	}
	items, _ := r.Body["TransactItems"].([]any)
	if len(items) == 0 || len(items) > 100 {
		return refuse("ValidationException", nil)
	}
	if rand.Float64() < t.faults.Conflict { //nolint:gosec // faults in a test need no secret
		reasons := noReasons(len(items))
		reasons[rand.IntN(len(items))] = "TransactionConflict" //nolint:gosec // faults in a test need no secret
		return refuse("TransactionCanceledException", reasons)
	}

	after := map[string]row{} // what each row becomes, where nil is gone
	reasons := noReasons(len(items))
	failed := false
	for i, item := range items {
		for kind, v := range item.(row) {
			o := v.(row)
			where := o["Key"]
			if kind == "Put" {
				where = o["Item"]
			}
			key := keyOf(where)
			if _, twice := after[key]; twice {
				return refuse("ValidationException", nil)
			}
			old := t.rows[key]
			ok, known := condition(o, old)
			if !known {
				return t.unknown(fmt.Sprintf("the condition %v", o["ConditionExpression"]))
			}
			if !ok {
				reasons[i], failed = "ConditionalCheckFailed", true
			}
			switch kind {
			case "Put":
				after[key] = o["Item"].(row)
			case "Delete":
				after[key] = nil
			case "ConditionCheck":
				after[key] = old
			case "Update":
				updated, known := update(o, old)
				if !known {
					return t.unknown(fmt.Sprintf("the update %v", o["UpdateExpression"]))
				}
				after[key] = updated
			}
		}
	}
	if failed {
		return refuse("TransactionCanceledException", reasons)
	}
	for key, item := range after {
		if item == nil {
			delete(t.rows, key)
		} else {
			t.rows[key] = item
		}
	}
	t.done[token] = r
	if rand.Float64() < t.faults.LostReply { //nolint:gosec // faults in a test need no secret
		return Lost, ""
	}
	return reply(row{})
}

func condition(o, old row) (ok, known bool) {
	switch o["ConditionExpression"] {
	case nil:
		return true, true
	case "attribute_not_exists(PK)":
		return old == nil, true
	case "seq = :last":
		return old != nil && reflect.DeepEqual(old["seq"], o["ExpressionAttributeValues"].(row)[":last"]), true
	case "rev = :was":
		return old != nil && reflect.DeepEqual(old["rev"], o["ExpressionAttributeValues"].(row)[":was"]), true
	case "attribute_not_exists(PK) OR #audience = :audience":
		name, _ := o["ExpressionAttributeNames"].(row)["#audience"].(string)
		return old == nil || reflect.DeepEqual(old[name], o["ExpressionAttributeValues"].(row)[":audience"]), true
	case "attribute_not_exists(#count) OR #count < :most":
		name, _ := o["ExpressionAttributeNames"].(row)["#count"].(string)
		count, had := old[name]
		return !had || number(count).Cmp(number(o["ExpressionAttributeValues"].(row)[":most"])) < 0, true
	}
	return false, false
}

var updates = regexp.MustCompile(`^SET (rev|#ttl) = (:rev|:ttl) ADD (#\w+ :\w+(?:, #\w+ :\w+)*)$`)

func update(o, old row) (updated row, known bool) {
	expression, _ := o["UpdateExpression"].(string)
	parts := updates.FindStringSubmatch(expression)
	if parts == nil {
		return nil, false
	}
	names, _ := o["ExpressionAttributeNames"].(row)
	values := o["ExpressionAttributeValues"].(row)
	updated = row{}
	for _, from := range []row{o["Key"].(row), old} {
		for name, value := range from {
			updated[name] = value
		}
	}
	set := parts[1]
	if full, ok := names[set].(string); ok {
		set = full
	}
	updated[set] = values[parts[2]]
	for add := range strings.SplitSeq(parts[3], ", ") {
		placeholder, value, _ := strings.Cut(add, " ")
		name := names[placeholder].(string)
		sum := number(values[value])
		if had, ok := updated[name]; ok {
			sum.Add(sum, number(had))
		}
		updated[name] = row{"N": sum.String()}
	}
	return updated, true
}

func number(v any) *big.Int {
	n, ok := new(big.Int).SetString(v.(row)["N"].(string), 10)
	if !ok {
		panic("not a whole number")
	}
	return n
}

func keyOf(item any) string {
	i := item.(row)
	return i["PK"].(row)["S"].(string) + "\x00" + i["SK"].(row)["S"].(string)
}

func noReasons(n int) []string {
	reasons := make([]string, n)
	for i := range reasons {
		reasons[i] = "None"
	}
	return reasons
}

// Cancelled is AWS's answer to a transaction that did nothing, with the reason for each of its items.
func Cancelled(reasons ...string) (int, string) {
	return refuse("TransactionCanceledException", reasons)
}

func refuse(kind string, reasons []string) (int, string) {
	body := row{"__type": "com.amazonaws.dynamodb.v20120810#" + kind, "Message": "refused"}
	list := []row{}
	for _, reason := range reasons {
		list = append(list, row{"Code": reason})
	}
	body["CancellationReasons"] = list
	_, text := reply(body)
	return http.StatusBadRequest, text
}

func (t *Table) unknown(what string) (int, string) {
	t.t.Errorf("the stand-in for DynamoDB doesn't know %s", what)
	return refuse("ValidationException", nil)
}

func reply(body row) (int, string) {
	text, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return http.StatusOK, string(text)
}
