package smoke_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

// slowestStart is the target in docs/design/COLD-START.md, 3 seconds, and one more for the network, as
// the pipeline runs far from Sydney.
const slowestStart = 4 * time.Second

// This is so that the cold start can't creep up unnoticed. A deployment that changes the function leaves
// it with no instances, so the first call after it is a cold one. After any other deployment the function
// may be warm, and this proves nothing. The file's name puts it before the tests that warm the function.
//
// It is one call. For a proper measurement, run make cold-start.
func TestColdStart(t *testing.T) {
	beMember(t) // another function does this, and it gets the token, so that the first call here doesn't wait for one
	client := loggedIn(t).WithoutRetry()
	for try := 1; ; try++ {
		start := time.Now()
		reply := client.Startup(smoke.CoreStartupRequest{})
		took := time.Since(start).Round(time.Millisecond)
		// A change of who may call can take a while to count. The function never gets a call that AWS refuses.
		if (reply.Status == http.StatusUnauthorized || reply.Status == http.StatusForbidden) && try < 12 {
			time.Sleep(5 * time.Second)
			continue
		}
		if reply.Status != http.StatusOK {
			t.Fatalf("the status is %d, not 200", reply.Status)
		}
		fits(t, "startup", reply)
		t.Logf("the first call took %s", took)
		if took > slowestStart {
			t.Errorf("the first call took %s, and the most it may take is %s: see docs/design/COLD-START.md", took, slowestStart)
		}
		return
	}
}
