package ingest

import (
	"context"

	"github.com/aws/aws-lambda-go/events"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/ingest/limits"
)

// OtherTypeCall answers ANY /sys/v1/types/{type}/{path+}: every call of a type that has no definition of its own
// yet. The caller gets a 501.
func (h *Handler) OtherTypeCall(
	context.Context, events.APIGatewayV2HTTPRequest, limits.Limits,
) (events.APIGatewayV2HTTPResponse, error) {
	return events.APIGatewayV2HTTPResponse{}, httpapi.ErrNotImplemented
}
