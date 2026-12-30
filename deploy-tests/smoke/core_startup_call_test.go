// These are the tests of startup, a call of the API core. The pipeline runs them against each environment
// after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

// The caller gets the account that it is a member of, and not the other one. What startup says of the inbox is tested
// with listThreads.
func TestCoreStartupGivesTheCallersAccount(t *testing.T) {
	beMember(t)
	startup(t)
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCoreStartupRefusesUnsigned(t *testing.T) {
	smoke.Core(t).Unsigned().Startup(smoke.CoreStartupRequest{}).Refused()
}
