// These are the tests of startup, a call of the API core. The pipeline runs them against each environment
// after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

// The caller gets the account that it is a member of, and not the other one. The body is not shown, as
// anyone can read the pipeline's log.
func TestCoreStartupGivesTheCallersAccount(t *testing.T) {
	beMember(t)
	reply := smoke.Core(t).Startup(smoke.CoreStartupRequest{})
	reply.Answered()
	fits(t, "startup", reply)
	if reply.Status != http.StatusOK {
		t.Fatalf("the status is %d, not 200", reply.Status)
	}
	if string(reply.Body) != `{"accounts":[{"id":"madeup1","language":"en"}]}` {
		t.Error("the body is not exactly the first made-up account")
	}
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCoreStartupRefusesUnsigned(t *testing.T) {
	smoke.Core(t).Unsigned().Startup(smoke.CoreStartupRequest{}).Refused()
}
