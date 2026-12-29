package api

import (
	"errors"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

// The test after a deployment checks what the caller gets: the 501, in core's own error shape.
func TestOtherIsNotImplemented(t *testing.T) {
	_, err := newHandler(t).Other(t.Context(), events.APIGatewayV2HTTPRequest{}, &member{t: t, accounts: []string{"a1"}})
	if !errors.Is(err, httpapi.ErrNotImplemented) {
		t.Errorf("the error is %v", err)
	}
}
