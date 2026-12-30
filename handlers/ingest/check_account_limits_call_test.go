package ingest

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/addresses"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const checkLimits = "PUT /sys/v1/checks/accounts/{acct}/limits"

// madeUpAccounts is AWS with both made-up accounts, one of which owns the address.
func madeUpAccounts(t *testing.T) (aws.Config, *awstest.Bucket) {
	t.Helper()
	bucket := awstest.NewBucket()
	config := awstest.New(t, dynamotest.NewTable(t, dynamotest.Faults{}), bucket).Config()
	items := addresses.Claim{
		Address: addresses.Address{Kind: madeup.AddressKind, Value: madeup.Address}, Account: madeup.Account,
	}.Items()
	for _, account := range []string{madeup.Account, madeup.OtherAccount} {
		items = append(items, rows.SettingsItem(account, rows.Settings{Language: madeup.Language}))
	}
	for _, item := range items {
		if _, err := dynamodb.NewFromConfig(config).PutItem(t.Context(), &dynamodb.PutItemInput{
			TableName: aws.String("main"), Item: item,
		}); err != nil {
			t.Fatal(err)
		}
	}
	return config, bucket
}

// checked is the reply for this account, after a check of both, as the tests after a deployment do it. The change is
// to the limits.
func checked(t *testing.T, account string, change func(*limited)) apitest.Reply {
	t.Helper()
	config, _ := madeUpAccounts(t)
	for _, first := range []string{madeup.Account, madeup.OtherAccount} {
		if reply := sendWith(t, checkLimits, config, first, ""); reply.Status != http.StatusOK {
			t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
		}
	}
	caller := &limited{t: t, aws: config, account: account}
	if change != nil {
		change(caller)
	}
	return sendAs(t, caller, checkLimits, account, "")
}

func outcomes(t *testing.T, reply apitest.Reply) map[string]string {
	t.Helper()
	apitest.Check(t, "checkAccountLimits", reply)
	var got map[string]string
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || reply.Status != http.StatusOK {
		t.Fatalf("the reply is %d %s", reply.Status, reply.Body)
	}
	return got
}

func TestCheckAccountLimits(t *testing.T) {
	for name, tc := range map[string]struct {
		broken  string   // the limit that lets everything through
		allowed []string // what it should not
	}{
		"the limits hold": {},
		"one-account is broken": {
			"one-account", []string{"otherRows", "otherFileRead", "otherFilesListed", "directory"},
		},
		"new-files is broken": {"new-files", []string{"otherFileAdded"}},
		"directory is broken": {"directory", []string{"rowsByDirectory"}},
	} {
		for _, account := range []string{madeup.Account, madeup.OtherAccount} {
			t.Run(name+", for "+account, func(t *testing.T) {
				want := map[string]string{
					"ownRows": "allowed", "ownFileAdded": "allowed", "ownFileRead": "allowed", "addressOwner": "allowed",
					"otherRows": "refused", "otherFileAdded": "refused", "otherFileRead": "refused",
					"otherFilesListed": "refused", "directory": "refused", "rowsByDirectory": "refused",
				}
				for _, try := range tc.allowed {
					want[try] = "allowed"
				}
				if got := outcomes(t, checked(t, account, func(l *limited) { l.broken = tc.broken })); !maps.Equal(got, want) {
					t.Errorf("it says %v", got)
				}
			})
		}
	}
}

// Otherwise the files would pile up, and there would be one that shows that a limit has failed when none has.
func TestCheckAccountLimitsAddsOneFile(t *testing.T) {
	config, bucket := madeUpAccounts(t)
	for range 2 {
		if got := outcomes(t, sendWith(t, checkLimits, config, madeup.Account, "")); got["ownFileAdded"] != "allowed" {
			t.Errorf("it says %v", got)
		}
	}
	if got := slices.Collect(maps.Keys(bucket.Files())); !slices.Equal(got, []string{"mail/madeup1/limits-check/file"}) {
		t.Errorf("the files are %v", got)
	}
}

// Nothing may be added to an account that is not made up, or in prod, which has no made-up ones.
func TestCheckAccountLimitsOnlyForMadeUpAccounts(t *testing.T) {
	config, bucket := madeUpAccounts(t)
	empty := awstest.New(t, dynamotest.NewTable(t, dynamotest.Faults{}), bucket).Config()
	for name, reply := range map[string]apitest.Reply{
		"another account":     sendWith(t, checkLimits, config, "a1", ""),
		"no made-up accounts": sendWith(t, checkLimits, empty, madeup.Account, ""),
	} {
		if reply.Status != http.StatusNotFound || reply.Body != `{"error":{"kind":"notFound"}}` {
			t.Errorf("%s: the reply is %d %s", name, reply.Status, reply.Body)
		}
		apitest.Check(t, "checkAccountLimits", reply)
	}
	if files := bucket.Files(); len(files) != 0 {
		t.Errorf("there are %d files", len(files))
	}
}

// An error that is not a refusal proves nothing.
func TestCheckAccountLimitsWhenAWSFails(t *testing.T) {
	config := dynamotest.New(t, func(dynamotest.Request) (int, string) {
		return http.StatusInternalServerError, `{"__type":"InternalServerError"}`
	}).Config()
	got := outcomes(t, sendAs(t, &limited{t: t, aws: config, account: madeup.Account, broken: "one-account"}, checkLimits, madeup.Account, ""))
	for _, try := range []string{"ownRows", "otherRows", "directory", "ownFileRead", "otherFileRead", "otherFilesListed"} {
		if got[try] != "failed" {
			t.Errorf("%s is %q", try, got[try])
		}
	}
}

// A call that can't get the credentials of its limit fails, and does without none.
func TestEachCallNeedsItsLimits(t *testing.T) {
	config, contentHash := uploaded(t, madeUpContent)
	bodies := map[string]string{
		resolve: `{"addresses":[{"kind":"madeup","value":"a"}]}`, prepare: preparation(fileJSON("raw", "text/plain")),
		postCommit: envelope(contentHash, ""), checkLimits: "",
	}
	for route, needed := range map[string][]string{
		resolve: {"directory"}, prepare: {"one-account", "new-files"}, postCommit: {"one-account", "new-files"},
		checkLimits: {"directory", "one-account", "new-files"},
	} {
		for _, missing := range needed {
			account := "a1"
			if route == checkLimits {
				account = madeup.Account
			}
			reply := sendAs(t, &limited{t: t, aws: config, account: account, missing: missing}, route, account, bodies[route])
			if reply.Status != http.StatusInternalServerError {
				t.Errorf("%s without %s: the status is %d", route, missing, reply.Status)
			}
		}
	}
}
