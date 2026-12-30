// These are the tests of startup, a call of the API core. The pipeline runs them against each environment
// after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// The caller gets the account that it is a member of, and not the other one. What startup says of the inbox is tested
// with listThreads.
func TestCoreStartupGivesTheCallersAccount(t *testing.T) {
	beMember(t)
	startup(t)
}

func TestCoreStartupNeedsOurLogin(t *testing.T) {
	needsOurLogin(t, func(client smoke.CoreClient) *deploytest.Reply {
		return client.Startup(smoke.CoreStartupRequest{})
	})
}
