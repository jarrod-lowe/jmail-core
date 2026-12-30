package dirlog

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func TestLast(t *testing.T) {
	for name, tc := range map[string]struct {
		body   string
		want   int64
		failed bool
	}{
		"none yet":         {body: `{}`},
		"some":             {body: `{"Item":{"seq":{"N":"41"}}}`, want: 41},
		"without a number": {body: `{"Item":{"PK":{"S":"DIRLOG"}}}`, failed: true},
	} {
		t.Run(name, func(t *testing.T) {
			server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return http.StatusOK, tc.body })
			got, err := Last(t.Context(), dynamodb.NewFromConfig(server.Config()), "main")
			if got != tc.want || (err != nil) != tc.failed {
				t.Errorf("it is %d, with the error %v", got, err)
			}
		})
	}
}

func TestRecord(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return http.StatusOK, `{}` })
	client := dynamodb.NewFromConfig(server.Config())
	for name, tc := range map[string]struct {
		last                     int64
		deleted                  []rows.Item
		condition, removed, next string
	}{
		"the first": {0, nil, `"ConditionExpression":"attribute_not_exists(PK)",`, ``, "1"},
		"a later one": {
			41, nil, `"ConditionExpression":"seq = :last","ExpressionAttributeValues":{":last":{"N":"41"}},`, ``, "42",
		},
		"one that removes a row": {
			0, []rows.Item{{rows.PK: rows.Text("old"), rows.SK: rows.Text("s")}},
			`"ConditionExpression":"attribute_not_exists(PK)",`, `"delete":{"L":[{"M":{"PK":{"S":"old"},"SK":{"S":"s"}}}]},`, "1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			writes := Record("main", tc.last, time.UnixMilli(1_800_000_000_123), []rows.Item{{rows.PK: rows.Text("p"), rows.SK: rows.Text("s")}}, tc.deleted)
			if _, err := client.TransactWriteItems(t.Context(), &dynamodb.TransactWriteItemsInput{TransactItems: writes}); err != nil {
				t.Fatal(err)
			}
			requests := server.Requests()
			got, err := json.Marshal(requests[len(requests)-1].Body["TransactItems"])
			if err != nil {
				t.Fatal(err)
			}
			number := "000000000000"[len(tc.next):] + tc.next
			want := `[{"Put":{` + tc.condition + `"Item":{"PK":{"S":"DIRLOG"},"SK":{"S":"META"},"seq":{"N":"` + tc.next + `"}},"TableName":"main"}},` +
				`{"Put":{"ConditionExpression":"attribute_not_exists(PK)","Item":{"PK":{"S":"DIRLOG"},"SK":{"S":"` + number + `"},` +
				`"at":{"N":"1800000000123"},` + tc.removed + `"put":{"L":[{"M":{"PK":{"S":"p"},"SK":{"S":"s"}}}]},"ttl":{"N":"1807776000"}},"TableName":"main"}}]`
			if string(got) != want {
				t.Errorf("it writes\n%s\nnot\n%s", got, want)
			}
		})
	}
}
