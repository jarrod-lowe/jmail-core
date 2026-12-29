package addresses

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
)

func marshal(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// table answers as a table where these addresses have owners. Each transaction gets the next of the answers.
func table(t *testing.T, owners map[string]string, transactions ...string) *dynamotest.Server {
	return dynamotest.New(t, func(r dynamotest.Request) (int, string) {
		if r.Operation == "TransactWriteItems" {
			reasons := transactions[0]
			transactions = transactions[1:]
			if reasons == "" {
				return http.StatusOK, `{}`
			}
			var codes []string
			for code := range strings.SplitSeq(reasons, " ") {
				codes = append(codes, `{"Code":"`+code+`"}`)
			}
			return http.StatusBadRequest, `{"__type":"com.amazonaws.dynamodb.v20120810#TransactionCanceledException",` +
				`"CancellationReasons":[` + strings.Join(codes, ",") + `]}`
		}
		key := marshal(t, r.Body["Key"])
		if r.Body["ConsistentRead"] != true {
			t.Errorf("the read of %s isn't consistent", key)
		}
		if key == `{"PK":{"S":"DIRLOG"},"SK":{"S":"META"}}` {
			return http.StatusOK, `{"Item":{"seq":{"N":"41"}}}`
		}
		for address, account := range owners {
			if key == `{"PK":{"S":"ADDR#`+address+`"},"SK":{"S":"META"}}` {
				return http.StatusOK, `{"Item":{"account":{"S":"` + account + `"}}}`
			}
		}
		return http.StatusOK, `{}`
	})
}

func TestOwnerIsThatOfTheFirstClaimed(t *testing.T) {
	a, b, nobody := Address{"madeup", "a"}, Address{"madeup", "b"}, Address{"madeup", "c"}
	long := Address{"madeup", strings.Repeat("é", 600)} // 600 characters, and 1,200 bytes
	for name, tc := range map[string]struct {
		candidates []Address
		want       string
		asked      int
	}{
		"the first of two":      {[]Address{a, b}, "a1", 1},
		"in the other order":    {[]Address{b, a}, "a2", 1},
		"after one of nobody's": {[]Address{nobody, b}, "a2", 2},
		"after one too long":    {[]Address{long, b}, "a2", 1},
		"nobody's":              {[]Address{nobody}, "", 1},
		"of another kind":       {[]Address{{"other", "a"}}, "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			server := table(t, map[string]string{"madeup#a": "a1", "madeup#b": "a2"})
			got, err := Owner(t.Context(), dynamodb.NewFromConfig(server.Config()), "main", tc.candidates)
			if err != nil || got != tc.want {
				t.Errorf("the owner is %q, with the error %v", got, err)
			}
			if asked := len(server.Requests()); asked != tc.asked {
				t.Errorf("it asked %d times, not %d", asked, tc.asked)
			}
		})
	}
}

func TestOwnerFailsIfTheRowsCannotBeRead(t *testing.T) {
	server := dynamotest.New(t, func(dynamotest.Request) (int, string) { return dynamotest.Denied() })
	if got, err := Owner(t.Context(), dynamodb.NewFromConfig(server.Config()), "main", []Address{{"madeup", "a"}}); err == nil {
		t.Errorf("the owner is %q, and there is no error", got)
	}
}

func TestClaim(t *testing.T) {
	const race = "None ConditionalCheckFailed None None None"
	for name, tc := range map[string]struct {
		owner        string
		transactions []string
		changed      bool
		err          error
		fails        bool // with any other error
	}{
		"nobody's":               {transactions: []string{""}, changed: true},
		"the account's already":  {owner: "a1"},
		"another account's":      {owner: "a2", err: ErrTaken},
		"no such account":        {transactions: []string{"ConditionalCheckFailed None None None None"}, err: ErrNoAccount},
		"after races it lost":    {transactions: []string{race, "None None None TransactionConflict None", ""}, changed: true},
		"one that keeps losing":  {transactions: strings.Split(strings.Repeat(race+",", claimTries), ","), fails: true},
		"refused in another way": {transactions: []string{"None ValidationError None None None"}, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			owners := map[string]string{}
			if tc.owner != "" {
				owners["madeup#a"] = tc.owner
			}
			server := table(t, owners, tc.transactions...)
			changed, err := Claim{Address{"madeup", "a"}, "a1"}.Write(t.Context(), dynamodb.NewFromConfig(server.Config()), "main")
			if changed != tc.changed || (err == nil) != (tc.err == nil && !tc.fails) || tc.err != nil && !errors.Is(err, tc.err) {
				t.Errorf("changed is %t, and the error %v", changed, err)
			}
		})
	}
}

func TestClaimRefusesAnAddressThatIsTooLong(t *testing.T) {
	for value, want := range map[string]error{
		strings.Repeat("a", 1017): nil, // with madeup# before it, 1,024 bytes
		strings.Repeat("a", 1018): ErrTooLong,
	} {
		server := table(t, nil, "")
		_, err := Claim{Address{"madeup", value}, "a1"}.Write(t.Context(), dynamodb.NewFromConfig(server.Config()), "main")
		if !errors.Is(err, want) {
			t.Errorf("with %d bytes, the error is %v", len(value), err)
		}
	}
}

func TestClaimWritesEverythingTogether(t *testing.T) {
	server := table(t, nil, "")
	if _, err := (Claim{Address{"madeup", "a#b"}, "a1"}).Write(t.Context(), dynamodb.NewFromConfig(server.Config()), "main"); err != nil {
		t.Fatal(err)
	}
	requests := server.Requests()
	writes, _ := requests[len(requests)-1].Body["TransactItems"].([]any)
	const (
		owner = `{"PK":{"S":"ADDR#madeup#a#b"},"SK":{"S":"META"},"account":{"S":"a1"}}`
		own   = `{"PK":{"S":"A#a1#OWN"},"SK":{"S":"madeup#a#b"}}`
		isNew = `{"Put":{"ConditionExpression":"attribute_not_exists(PK)","Item":`
	)
	if len(writes) != 5 {
		t.Fatalf("it made %d writes", len(writes))
	}
	for i, want := range []string{
		`{"ConditionCheck":{"ConditionExpression":"attribute_exists(PK)","Key":{"PK":{"S":"A#a1#STATE"},"SK":{"S":"META"}},"TableName":"main"}}`,
		isNew + owner + `,"TableName":"main"}}`,
		`{"Put":{"Item":` + own + `,"TableName":"main"}}`,
	} {
		if got := marshal(t, writes[i]); got != want {
			t.Errorf("write %d is\n%s\nnot\n%s", i, got, want)
		}
	}
	if got, want := marshal(t, writes[4]), `"put":{"L":[{"M":`+owner+`},{"M":`+own+`}]}`; !strings.Contains(got, want) {
		t.Errorf("the change is recorded as\n%s\nwithout\n%s", got, want)
	}
}
