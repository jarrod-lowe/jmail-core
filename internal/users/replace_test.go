package users

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

var newer = Login{"https://issuer.example/pool", "newer"}

// madeSam is a user in a table with these faults, as Create makes one.
func madeSam(t *testing.T, faults dynamotest.Faults) (*dynamodb.Client, *dynamotest.Table, Person) {
	t.Helper()
	table := dynamotest.NewTable(t, faults)
	client := dynamodb.NewFromConfig(table.Config())
	made, err := Create(t.Context(), client, "main", sam, "Sam Sample", settings)
	if err != nil {
		t.Fatal(err)
	}
	found, err := Find(t.Context(), client, "main", made.User.ID)
	if err != nil || found.User != made.User || !slices.Equal(found.Accounts, made.Accounts) || !slices.Equal(found.Logins, []Login{sam}) {
		t.Fatalf("it finds %+v, with the error %v", found, err)
	}
	return client, table, found
}

func TestReplace(t *testing.T) {
	for _, faults := range []dynamotest.Faults{{}, {Conflict: 0.5}} {
		client, _, was := madeSam(t, faults)
		before := stored(t, client)
		if err := Replace(t.Context(), client, "main", was, newer); err != nil {
			t.Fatal(err)
		}
		after := stored(t, client)
		change := after["DIRLOG 000000000002"]
		put, _ := change["put"].(*types.AttributeValueMemberL)
		deleted, _ := change["delete"].(*types.AttributeValueMemberL)
		if put == nil || deleted == nil || len(put.Value) != 3 || len(deleted.Value) != 3 {
			t.Fatalf("the change is recorded as %v", change)
		}
		for _, v := range deleted.Value {
			key := v.(*types.AttributeValueMemberM).Value
			if len(key) != 2 || !strings.Contains(text(key[rows.PK])+text(key[rows.SK]), sam.Partition()) {
				t.Errorf("it records that %v went", key)
			}
		}
		delete(after, "DIRLOG 000000000002")
		// With the new login's name in place of the old one's, nothing else is different.
		var want []string
		for key := range before {
			want = append(want, strings.ReplaceAll(key, sam.Partition(), newer.Partition()))
		}
		slices.Sort(want)
		if got := slices.Sorted(maps.Keys(after)); !slices.Equal(got, want) {
			t.Errorf("the rows are %v, not %v", got, want)
		}
		if user, err := Of(t.Context(), client, "main", newer); err != nil || user != was.User {
			t.Errorf("the new login is of %+v, with the error %v", user, err)
		}
		if _, err := Of(t.Context(), client, "main", sam); !errors.Is(err, ErrNobody) {
			t.Errorf("the old login is somebody's: %v", err)
		}
	}
}

func TestReplaceRefuses(t *testing.T) {
	client, _, was := madeSam(t, dynamotest.Faults{})
	kim := Login{sam.Issuer, "kim"}
	if _, err := Create(t.Context(), client, "main", kim, "Kim", settings); err != nil {
		t.Fatal(err)
	}
	stale := was
	stale.Logins = nil
	nobody := was
	nobody.ID = "nobody"
	before := stored(t, client)
	for name, tc := range map[string]struct {
		was  Person
		to   Login
		want error
	}{
		"another user's login":     {was, kim, ErrTaken},
		"the user's own login":     {was, sam, ErrTaken},
		"logins that have changed": {stale, newer, ErrChanged},
		"a user there isn't":       {nobody, newer, ErrNoUser},
	} {
		if err := Replace(t.Context(), client, "main", tc.was, tc.to); !errors.Is(err, tc.want) {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
	if after := stored(t, client); len(after) != len(before) {
		t.Error("something changed")
	}
}

// Of two that change the same user at once, one goes through and the other is told.
func TestReplaceSideBySide(t *testing.T) {
	client, _, was := madeSam(t, dynamotest.Faults{Conflict: 0.1})
	errs := make(chan error)
	for i := range 2 {
		go func() { errs <- Replace(t.Context(), client, "main", was, Login{sam.Issuer, fmt.Sprint("new", i)}) }()
	}
	first, second := <-errs, <-errs
	if (first == nil) == (second == nil) || !errors.Is(errors.Join(first, second), ErrChanged) {
		t.Errorf("the errors are %v and %v", first, second)
	}
	found, err := Find(t.Context(), client, "main", was.ID)
	if err != nil || len(found.Logins) != 1 {
		t.Errorf("the user has the logins %v, with the error %v", found.Logins, err)
	}
}

func TestFindReadsEveryPage(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if r.Body["ExclusiveStartKey"] == nil {
			return http.StatusOK, `{"Items":[{"PK":{"S":"USER#u1"},"SK":{"S":"ACCT#a1"}}],"LastEvaluatedKey":{"PK":{"S":"USER#u1"},"SK":{"S":"ACCT#a1"}}}`
		}
		return http.StatusOK, `{"Items":[{"PK":{"S":"USER#u1"},"SK":{"S":"APP#web#x"}},{"PK":{"S":"USER#u1"},"SK":{"S":"LOGIN#https://i.example#s"}},` +
			`{"PK":{"S":"USER#u1"},"SK":{"S":"META"},"name":{"S":"Sam"}}]}`
	}).Config())
	found, err := Find(t.Context(), client, "main", "u1")
	if err != nil || found.Name != "Sam" || len(found.Accounts) != 1 || !slices.Equal(found.Logins, []Login{{"https://i.example", "s"}}) {
		t.Errorf("it finds %+v, with the error %v", found, err)
	}
}

func TestReplaceFails(t *testing.T) {
	client, table, was := madeSam(t, dynamotest.Faults{})
	for name, tc := range map[string]struct {
		broken string // the operation that doesn't work
		reason string // why a transaction does nothing, or not allowed if empty
	}{
		"it may not read the last change": {"GetItem", ""},
		"it may not read the user":        {"Query", ""},
		"it may not write":                {"TransactWriteItems", ""},
		"the transaction is wrong":        {"TransactWriteItems", "ValidationError"},
		"others always come first":        {"TransactWriteItems", "TransactionConflict"},
	} {
		t.Run(name, func(t *testing.T) {
			before := stored(t, client)
			broken := dynamodb.NewFromConfig(dynamotest.New(t, func(r dynamotest.Request) (int, string) {
				switch {
				case r.Operation != tc.broken:
					return table.Answer(r)
				case tc.reason != "":
					return dynamotest.Cancelled("None", tc.reason)
				}
				return dynamotest.Denied()
			}).Config())
			if err := Replace(t.Context(), broken, "main", was, newer); err == nil {
				t.Error("there is no error")
			}
			if len(stored(t, client)) != len(before) {
				t.Error("something changed")
			}
		})
	}
}

func TestReplaceTooMuchAtOnce(t *testing.T) {
	client := dynamodb.NewFromConfig(dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if r.Operation != "Query" {
			if r.Operation == "TransactWriteItems" {
				t.Error("it wrote something")
			}
			return http.StatusOK, `{}`
		}
		body := `{"Items":[{"PK":{"S":"USER#u1"},"SK":{"S":"META"},"name":{"S":"Sam"}}`
		for i := range maxWrites - 3 { // with the new login's own two rows, and two of the list of changes, one too many
			body += fmt.Sprintf(`,{"PK":{"S":"USER#u1"},"SK":{"S":"ACCT#a%d"}}`, i)
		}
		return http.StatusOK, body + `]}`
	}).Config())
	if err := Replace(t.Context(), client, "main", Person{User: User{ID: "u1"}}, newer); !errors.Is(err, ErrTooMany) {
		t.Errorf("the error is %v", err)
	}
}
