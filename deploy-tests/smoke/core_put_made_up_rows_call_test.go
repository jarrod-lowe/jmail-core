// These are the tests of putMadeUpRows, a call of the API core, which makes the accounts that other tests
// need. The pipeline runs them against each environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// beMember makes the role that runs the tests a member of the first made-up account. It skips the test in
// prod, where the tests have no account.
func beMember(t *testing.T) {
	t.Helper()
	if deploytest.EnvironmentType(t) == deploytest.Prod {
		t.Skip("prod has no made-up accounts")
	}
	reply := smoke.Core(t).PutMadeUpRows(smoke.CorePutMadeUpRowsRequest{})
	reply.Answered()
	fits(t, "putMadeUpRows", reply)
	if reply.Status != http.StatusNoContent {
		t.Fatalf("the status is %d, not 204", reply.Status)
	}
}

// Repeating it changes nothing.
func TestCorePutMadeUpRowsTwice(t *testing.T) {
	beMember(t)
	beMember(t)
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCorePutMadeUpRowsRefusesUnsigned(t *testing.T) {
	smoke.Core(t).Unsigned().PutMadeUpRows(smoke.CorePutMadeUpRowsRequest{}).Refused()
}
