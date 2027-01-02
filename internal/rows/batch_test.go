package rows_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func some(n int) []rows.Item {
	items := make([]rows.Item, n)
	for i := range items {
		items[i] = rows.Item{rows.PK: rows.Text("p"), rows.SK: rows.Text(fmt.Sprintf("%03d", i))}
	}
	return items
}

// left is DynamoDB's answer that it wrote none of these.
func left(r dynamotest.Request) (int, string) {
	body, err := json.Marshal(map[string]any{"UnprocessedItems": r.Body["RequestItems"]})
	if err != nil {
		panic(err)
	}
	return http.StatusOK, string(body)
}

func TestPutAll(t *testing.T) {
	for _, n := range []int{0, 1, 25, 26, 260} {
		table := dynamotest.NewTable(t, dynamotest.Faults{})
		var mu sync.Mutex
		had := map[string]bool{}
		server := dynamotest.New(t, func(r dynamotest.Request) (int, string) {
			writes := r.Body["RequestItems"].(map[string]any)["main"].([]any)
			mu.Lock()
			defer mu.Unlock()
			key := fmt.Sprint(writes[len(writes)-1])
			if len(writes) == 1 || had[key] {
				return table.Answer(r)
			}
			// Busy, so it writes all but the last, and says so.
			had[key] = true
			busy := maps.Clone(r.Body)
			busy["RequestItems"] = map[string]any{"main": writes[:len(writes)-1]}
			if status, body := table.Answer(dynamotest.Request{Operation: r.Operation, Body: busy}); status != http.StatusOK {
				return status, body
			}
			return left(dynamotest.Request{Body: map[string]any{"RequestItems": map[string]any{"main": writes[len(writes)-1:]}}})
		})
		if err := rows.PutAll(t.Context(), dynamodb.NewFromConfig(server.Config()), "main", some(n)); err != nil {
			t.Errorf("of %d rows: %v", n, err)
		}
		reply, err := dynamodb.NewFromConfig(table.Config()).Scan(t.Context(), &dynamodb.ScanInput{TableName: new("main")})
		if err != nil || len(reply.Items) != n {
			t.Errorf("of %d rows, %d are there, and the error is %v", n, len(reply.Items), err)
		}
	}
}

func TestReadAll(t *testing.T) {
	table := dynamotest.NewTable(t, dynamotest.Faults{})
	client := dynamodb.NewFromConfig(table.Config())
	items := some(250)
	if err := rows.PutAll(t.Context(), client, "main", items); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 1, 100, 101, 250} {
		found, err := rows.ReadAll(t.Context(), client, "main", items[:n], nil)
		if err != nil || len(found) != n {
			t.Errorf("of %d rows it reads %d, with the error %v", n, len(found), err)
		}
	}
	if _, err := rows.ReadAll(t.Context(), dynamodb.NewFromConfig(dynamotest.New(t, func(dynamotest.Request) (int, string) {
		return http.StatusBadRequest, `{"__type":"ValidationException"}`
	}).Config()), "main", items, nil); err == nil {
		t.Error("there is no error")
	}
}

func TestPutAllGivesUp(t *testing.T) {
	server := dynamotest.New(t, left)
	if err := rows.PutAll(t.Context(), dynamodb.NewFromConfig(server.Config()), "main", some(3)); err == nil {
		t.Error("it says that the rows are there")
	}
	if n := len(server.Requests()); n != 5 {
		t.Errorf("it asked %d times", n)
	}
}
