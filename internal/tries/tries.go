// Package tries says how a try to pass the limits of a function's credentials ended. The functions with limits use it to
// check themselves after each deploy.
package tries

import (
	"context"
	"errors"
	"log/slog"

	"github.com/aws/smithy-go"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambdalimits"
)

// The outcomes, as Outcome in api/openapi.yaml has them.
const (
	Allowed = "allowed"
	Refused = "refused"
	Failed  = "failed" // an error that is not a refusal, so it proves nothing
)

// Outcome is how the try with this name ended, by its error. An account with no settings was still read, so that was
// allowed. A failure goes to the log.
func Outcome(ctx context.Context, try string, err error) string {
	if err == nil || errors.Is(err, rows.ErrNoSettings) {
		return Allowed
	}
	if errors.Is(err, lambdalimits.ErrRefused) || denied(err) {
		return Refused
	}
	slog.ErrorContext(ctx, "a try to pass the limits failed, and was not refused", "try", try, "error", err)
	return Failed
}

// denied says whether AWS refused the credentials. DynamoDB and S3 have a code each for that.
func denied(err error) bool {
	answer, ok := errors.AsType[smithy.APIError](err)
	return ok && (answer.ErrorCode() == "AccessDeniedException" || answer.ErrorCode() == "AccessDenied")
}
