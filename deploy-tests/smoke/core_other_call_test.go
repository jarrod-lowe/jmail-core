// These are the tests of other, the call of the API core that takes whatever has no call of its own.
// The pipeline runs them against each environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"mime"
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

// requests are for a path that core will never have, so they change nothing and can run in any environment.
var requests = map[string]smoke.CoreOtherRequest{
	"GET":  {Method: http.MethodGet, Path: "no-such-call"},
	"POST": {Method: http.MethodPost, Path: "no-such-call", Body: struct{}{}},
}

// A signed request reaches the function, which answers 501 in core's own error shape. It also shows that
// the function was given its table's name, as it does not start without one.
func TestCoreOtherIsNotImplemented(t *testing.T) {
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			reply := smoke.Core(t).Other(request)
			reply.Answered()
			fits(t, "other", reply)
			if reply.Status != http.StatusNotImplemented {
				t.Errorf("the status is %d, not 501", reply.Status)
			}
			if got, _, err := mime.ParseMediaType(reply.Header.Get("Content-Type")); err != nil || got != "application/json" {
				t.Errorf("the content type is %q, not application/json", reply.Header.Get("Content-Type"))
			}
			// The body is not shown, as anyone can read the pipeline's log.
			if string(reply.Body) != `{"error":{"kind":"serverFail"}}` {
				t.Error("the body is not exactly the error shape with the kind serverFail")
			}
		})
	}
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCoreOtherRefusesUnsigned(t *testing.T) {
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			smoke.Core(t).Unsigned().Other(request).Refused()
		})
	}
}
