package users

import (
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

var (
	sam      = Login{"https://issuer.example/pool", "sam"}
	settings = rows.Settings{Name: "Sam's mail", Language: "mi"}
	anID     = regexp.MustCompile(`^[a-z0-9]{20,64}$`)
)

// stored are the rows, by partition and sort key, each as its other fields.
func stored(t *testing.T, client *dynamodb.Client) map[string]rows.Item {
	t.Helper()
	reply, err := client.Scan(t.Context(), &dynamodb.ScanInput{TableName: aws.String("main")})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]rows.Item{}
	for _, row := range reply.Items {
		key := text(row[rows.PK]) + " " + text(row[rows.SK])
		delete(row, rows.PK)
		delete(row, rows.SK)
		found[key] = row
	}
	return found
}

func text(v types.AttributeValue) string {
	s, _ := v.(*types.AttributeValueMemberS)
	if s == nil {
		return ""
	}
	return s.Value
}

func TestCreateWritesEveryRow(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())
	made, err := Create(t.Context(), client, "main", sam, "Sam Sample", settings)
	if err != nil {
		t.Fatal(err)
	}
	if !made.New || made.User.Name != "Sam Sample" || len(made.Accounts) != 1 || !anID.MatchString(made.User.ID) ||
		!anID.MatchString(made.Accounts[0]) || made.Accounts[0] == made.User.ID {
		t.Fatalf("it made %+v", made)
	}
	user, account := made.User.ID, made.Accounts[0]
	got := stored(t, client)
	change := got["DIRLOG 000000000001"]
	for key, want := range map[string]map[string]string{
		"LOGIN#https://issuer.example/pool#sam META":              {"user": user, "name": "Sam Sample"},
		"LOGIN#https://issuer.example/pool#sam ACCT#" + account:   {},
		"USER#" + user + " META":                                  {"name": "Sam Sample"},
		"USER#" + user + " ACCT#" + account:                       {"role": "owner"},
		"USER#" + user + " LOGIN#https://issuer.example/pool#sam": {},
		"ACCTS " + account:                                        {},
		"A#" + account + "#STATE META":                            {"name": "Sam's mail", "language": "mi"},
	} {
		row, ok := got[key]
		if !ok || len(row) != len(want) {
			t.Errorf("the row %s is %v", key, row)
		}
		for field, value := range want {
			if text(row[field]) != value {
				t.Errorf("the row %s has the wrong %s", key, field)
			}
		}
		delete(got, key)
	}
	delete(got, "DIRLOG META")
	delete(got, "DIRLOG 000000000001")
	if len(got) != 0 {
		t.Errorf("there are more rows: %v", got)
	}
	// Whoever applies the change again needs every row of it.
	if put, _ := change["put"].(*types.AttributeValueMemberL); put == nil || len(put.Value) != 7 {
		t.Errorf("the change is recorded as %v", change)
	}

	if found, err := Of(t.Context(), client, "main", sam); err != nil || found != made.User {
		t.Errorf("the login is of %+v, with the error %v", found, err)
	}
	if found, err := Of(t.Context(), client, "main", Login{sam.Issuer, "other"}); err != ErrNobody { //nolint:errorlint // it isn't wrapped
		t.Errorf("another login is of %+v, with the error %v", found, err)
	}
}

func TestCreateAgainChangesNothing(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())
	first, err := Create(t.Context(), client, "main", sam, "Sam Sample", settings)
	if err != nil {
		t.Fatal(err)
	}
	before := len(stored(t, client))
	again, err := Create(t.Context(), client, "main", sam, "Another name", settings)
	if err != nil || again.New || again.User != first.User || !slices.Equal(again.Accounts, first.Accounts) {
		t.Errorf("the second time gives %+v, with the error %v", again, err)
	}
	if after := len(stored(t, client)); after != before {
		t.Errorf("there were %d rows, and now %d", before, after)
	}
}

// Those for one login make one user, and those for others lose no change of the list.
func TestCreateSideBySide(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{Conflict: 0.1}).Config())
	var group sync.WaitGroup
	for range 3 {
		for _, subject := range []string{"sam", "kim"} {
			group.Go(func() {
				if _, err := Create(t.Context(), client, "main", Login{sam.Issuer, subject}, subject, settings); err != nil {
					t.Error(err)
				}
			})
		}
	}
	group.Wait()
	count := map[string]int{}
	for key := range stored(t, client) {
		partition, _, _ := strings.Cut(key, " ")
		kind, _, _ := strings.Cut(partition, "#")
		count[kind]++
	}
	want := map[string]int{"LOGIN": 4, "USER": 6, "ACCTS": 2, "A": 2, "DIRLOG": 3}
	for kind, n := range want {
		if count[kind] != n {
			t.Errorf("there are %d rows of %s, not %d", count[kind], kind, n)
		}
	}
}

func TestCreateFails(t *testing.T) {
	for name, answer := range map[string]dynamotest.Answer{
		"it may not read": func(dynamotest.Request) (int, string) { return dynamotest.Denied() },
		"it may not write": func(r dynamotest.Request) (int, string) {
			if r.Operation == "TransactWriteItems" {
				return dynamotest.Denied()
			}
			return http.StatusOK, `{}`
		},
		"the transaction is wrong": func(r dynamotest.Request) (int, string) {
			if r.Operation == "TransactWriteItems" {
				return dynamotest.Cancelled("None", "ValidationError")
			}
			return http.StatusOK, `{}`
		},
		"others always come first": func(r dynamotest.Request) (int, string) {
			if r.Operation == "TransactWriteItems" {
				return dynamotest.Cancelled("None", "TransactionConflict")
			}
			return http.StatusOK, `{}`
		},
		"an account and no user": func(r dynamotest.Request) (int, string) {
			if r.Operation == "TransactWriteItems" {
				t.Error("it wrote something")
			}
			return http.StatusOK, `{"Items":[{"PK":{"S":"x"},"SK":{"S":"ACCT#a1"}}],"Count":1}`
		},
		"a user with no name": func(dynamotest.Request) (int, string) {
			return http.StatusOK, `{"Items":[{"PK":{"S":"x"},"SK":{"S":"META"},"user":{"S":"u1"}}],"Count":1}`
		},
	} {
		t.Run(name, func(t *testing.T) {
			client := dynamodb.NewFromConfig(dynamotest.New(t, answer).Config())
			if made, err := Create(t.Context(), client, "main", sam, "Sam", settings); err == nil {
				t.Errorf("it made %+v, and there is no error", made)
			}
		})
	}
}

func TestAccounts(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.NewTable(t, dynamotest.Faults{}).Config())
	if ids, err := Accounts(t.Context(), client, "main"); err != nil || len(ids) != 0 {
		t.Errorf("with none, it gives %q, with the error %v", ids, err)
	}
	var want []string
	for _, name := range []string{"sam", "kim"} {
		made, err := Create(t.Context(), client, "main", Login{"https://i.example", name}, name, rows.Settings{Name: name, Language: "en"})
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, made.Accounts...)
	}
	slices.Sort(want)
	if ids, err := Accounts(t.Context(), client, "main"); err != nil || !slices.Equal(ids, want) {
		t.Errorf("it gives %q, and not %q, with the error %v", ids, want, err)
	}
	client = dynamodb.NewFromConfig(dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() }).Config())
	if _, err := Accounts(t.Context(), client, "main"); err == nil {
		t.Error("it hides that it can't read them")
	}
}

func TestOfFails(t *testing.T) {
	for name, answer := range map[string]dynamotest.Answer{
		"it may not read": func(dynamotest.Request) (int, string) { return dynamotest.Denied() },
		"no user": func(dynamotest.Request) (int, string) {
			return http.StatusOK, `{"Item":{"PK":{"S":"x"},"name":{"S":"Sam"}}}`
		},
	} {
		t.Run(name, func(t *testing.T) {
			client := dynamodb.NewFromConfig(dynamotest.New(t, answer).Config())
			if user, err := Of(t.Context(), client, "main", sam); err == nil {
				t.Errorf("it is of %+v, and there is no error", user)
			}
		})
	}
}

func TestGoodName(t *testing.T) {
	for name, want := range map[string]bool{
		"Sam Sample": true, "山田": true, strings.Repeat("é", MaxName): true,
		"": false, " Sam": false, "Sam\n": false, "S\x00am": false, "\xff": false, strings.Repeat("a", MaxName+1): false,
	} {
		if GoodName(name) != want {
			t.Errorf("%q: it isn't %t", name, want)
		}
	}
}

// The API's document has the same length.
func TestMaxNameIsTheAPIs(t *testing.T) {
	var document struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct{ MaxLength int }
			}
		}
	}
	if err := json.Unmarshal(readDocument(t), &document); err != nil {
		t.Fatal(err)
	}
	for _, schema := range []string{"User", "Account"} {
		if got := document.Components.Schemas[schema].Properties["name"].MaxLength; got != MaxName {
			t.Errorf("the name of %s has at most %d characters, not %d", schema, got, MaxName)
		}
	}
}

func readDocument(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../../rdk-managed/openapi/core.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}
