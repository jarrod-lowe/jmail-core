package smoke_test

import (
	"testing"

	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// fits fails the test unless api/openapi.yaml allows this reply to the call with this operationId. Use it for each reply
// that core gives. AWS's own refusals have another shape, so they are not for this.
func fits(t *testing.T, operation string, reply *deploytest.Reply) {
	t.Helper()
	apitest.Check(t, operation, apitest.Reply{
		Status: reply.Status, ContentType: reply.Header.Get("Content-Type"),
		CacheControl: reply.Header.Get("Cache-Control"), ETag: reply.Header.Get("ETag"), RetryAfter: reply.Header.Get("Retry-After"),
		Body: string(reply.Body),
	})
}
