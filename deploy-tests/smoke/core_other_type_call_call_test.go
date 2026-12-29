// These are the tests of otherTypeCall, the call of the API core that takes whatever a message type sends that has
// no call of its own. The pipeline runs them against each environment after it has deployed it. To run them
// yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
package smoke_test

import (
	"net/http"
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploy-tests/smoke"
)

// typeRequest is for a type and a path that core will never have, so it changes nothing and can run anywhere.
var typeRequest = smoke.CoreOtherTypeCallRequest{
	Method: http.MethodPost, Type: "madeup", Path: "no-such-call", Body: struct{}{},
}

// A signed request reaches the function, which answers 501 in core's own error shape.
func TestCoreOtherTypeCallIsNotImplemented(t *testing.T) {
	reply := smoke.Core(t).OtherTypeCall(typeRequest)
	reply.Answered()
	fits(t, "otherTypeCall", reply)
	if reply.Status != http.StatusNotImplemented {
		t.Errorf("the status is %d, not 501", reply.Status)
	}
	if string(reply.Body) != `{"error":{"kind":"serverFail"}}` {
		t.Error("the body is not exactly the error shape with the kind serverFail")
	}
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCoreOtherTypeCallRefusesUnsigned(t *testing.T) {
	smoke.Core(t).Unsigned().OtherTypeCall(typeRequest).Refused()
}
