package quota

import (
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

var (
	hourly = Limit{Name: "made-up", Most: 200, Window: time.Hour}
	sam    = Who{Account: "a1", Issuer: "https://issuer.example/pool", Subject: "sam"}
	hour   = time.Unix(1798588800, 0) // the start of one
)

func use(t *testing.T, client *dynamodb.Client, who Who, now time.Time) time.Duration {
	t.Helper()
	wait, err := hourly.Use(t.Context(), client, "main", who, now)
	if err != nil {
		t.Fatal(err)
	}
	return wait
}

func TestUse(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())
	for i := range 200 {
		if wait := use(t, client, sam, hour.Add(time.Duration(i)*time.Second)); wait != 0 {
			t.Fatalf("number %d has to wait %s", i+1, wait)
		}
	}
	for after, want := range map[time.Duration]time.Duration{
		0:                            time.Hour,
		15 * time.Minute:             45 * time.Minute,
		time.Hour - time.Second:      time.Second,
		time.Hour - time.Millisecond: time.Second,
	} {
		if wait := use(t, client, sam, hour.Add(after)); wait != want {
			t.Errorf("%s into the hour, number 201 has to wait %s, not %s", after, wait, want)
		}
	}
	for name, who := range map[string]Who{
		"another person":           {sam.Account, sam.Issuer, "kim"},
		"a person of another pool": {sam.Account, sam.Issuer + "2", sam.Subject},
		"another account":          {"a2", sam.Issuer, sam.Subject},
	} {
		if wait := use(t, client, who, hour); wait != 0 {
			t.Errorf("%s has to wait %s", name, wait)
		}
	}
	if wait := use(t, client, sam, hour.Add(time.Hour)); wait != 0 {
		t.Errorf("in the next hour it has to wait %s", wait)
	}
}

func TestManyAtOnce(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())
	var allowed atomic.Int32
	var group sync.WaitGroup
	for range 250 {
		group.Go(func() {
			wait, err := hourly.Use(t.Context(), client, "main", sam, hour)
			if err != nil {
				t.Error(err)
			} else if wait == 0 {
				allowed.Add(1)
			}
		})
	}
	group.Wait()
	if n := allowed.Load(); n != 200 {
		t.Errorf("%d were allowed", n)
	}
}

func TestTheRow(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())
	now := hour.Add(15 * time.Minute)
	use(t, client, sam, now)
	use(t, client, sam, now)
	key := hourly.Key(sam, now)
	reply, err := client.GetItem(t.Context(), &dynamodb.GetItemInput{TableName: aws.String("main"), Key: key, ConsistentRead: aws.Bool(true)})
	if err != nil {
		t.Fatal(err)
	}
	want := rows.Item{
		rows.PK: rows.Text("A#a1#STATE"), rows.SK: key[rows.SK], "count": rows.Number(2), rows.TTL: rows.Number(hour.Add(25 * time.Hour).Unix()),
	}
	if !reflect.DeepEqual(reply.Item, want) {
		t.Errorf("the row is %v", reply.Item)
	}
}

func TestKey(t *testing.T) {
	sort := func(issuer, subject string) string {
		return hourly.Key(Who{"a1", issuer, subject}, hour)[rows.SK].(*types.AttributeValueMemberS).Value
	}
	if got := sort("i", "s"); !strings.HasPrefix(got, "LIMIT#made-up#1798588800#") {
		t.Errorf("the key is %s", got)
	}
	if sort("i#a", "b") == sort("i", "a#b") {
		t.Error("two logins have the same key")
	}
	if n := len(sort(strings.Repeat("i", 2000), strings.Repeat("s", 2000))); n > 1024 {
		t.Errorf("a sort key has %d bytes, and DynamoDB takes 1,024", n)
	}
}

func TestAWSFails(t *testing.T) {
	for name, answer := range map[string]dynamotest.Answer{
		"refused": func(dynamotest.Request) (int, string) { return dynamotest.Denied() },
		"broken": func(dynamotest.Request) (int, string) {
			return http.StatusInternalServerError, `{"__type":"InternalServerError"}`
		},
	} {
		client := dynamodb.NewFromConfig(dynamotest.New(t, answer).Config())
		if _, err := hourly.Use(t.Context(), client, "main", sam, hour); err == nil || strings.Contains(err.Error(), sam.Subject) {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
}
