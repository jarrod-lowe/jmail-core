// These are the tests of checkAccountLimits, a call of the API core. The pipeline runs them against each
// environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

func checkAccountLimits(t *testing.T, account string) *deploytest.Reply {
	t.Helper()
	reply := smoke.Core(t).CheckAccountLimits(smoke.CoreCheckAccountLimitsRequest{Acct: account})
	reply.Answered()
	fits(t, "checkAccountLimits", reply)
	return reply
}

// AWS refuses the credentials of a call for one account everything but that account's rows and files. Never remove this
// test: it is what shows that a mistake in the code can't put one person's mail in another's account.
func TestCoreCheckAccountLimitsKeepsAccountsApart(t *testing.T) {
	beMember(t) // which makes sure that both accounts are there
	accounts := []string{madeup.Account, madeup.OtherAccount}
	for _, account := range accounts { // so that each has the file that the other's check tries to read
		if reply := checkAccountLimits(t, account); reply.Status != http.StatusOK {
			t.Fatalf("the status is %d, not 200", reply.Status)
		}
	}
	for _, account := range accounts {
		t.Run(account, func(t *testing.T) {
			var got map[string]string
			checkAccountLimits(t, account).JSON(&got)
			for try, want := range map[string]string{
				// Without these, a refusal of the others would prove nothing.
				"ownRows":      "allowed",
				"ownFileAdded": "allowed",
				"ownFileRead":  "allowed",
				"addressOwner": "allowed",

				"otherRows":        "refused",
				"otherFileAdded":   "refused",
				"otherFileRead":    "refused",
				"otherFilesListed": "refused",
				"directory":        "refused",
				"rowsByDirectory":  "refused",
			} {
				if got[try] != want {
					t.Errorf("%s was %q, not %q", try, got[try], want)
				}
			}
		})
	}
}

// Nothing is added to an account that isn't made up.
func TestCoreCheckAccountLimitsOnlyForMadeUpAccounts(t *testing.T) {
	if reply := checkAccountLimits(t, "nosuchaccount"); reply.Status != http.StatusNotFound {
		t.Errorf("the status is %d, not 404", reply.Status)
	}
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCoreCheckAccountLimitsRefusesUnsigned(t *testing.T) {
	smoke.Core(t).Unsigned().CheckAccountLimits(smoke.CoreCheckAccountLimitsRequest{Acct: madeup.Account}).Refused()
}
