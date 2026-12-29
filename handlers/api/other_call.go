package api

import (
	"context"

	"github.com/aws/aws-lambda-go/events"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

// Other answers ANY /v1/{path+}: every call that has no definition of its own yet. The caller
// gets a 501.
func (h *Handler) Other(
	_ context.Context, _ events.APIGatewayV2HTTPRequest,
) (events.APIGatewayV2HTTPResponse, error) {
	return events.APIGatewayV2HTTPResponse{}, httpapi.ErrNotImplemented
}
