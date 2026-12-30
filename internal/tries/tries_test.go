package tries

import (
	"errors"
	"fmt"
	"testing"

	"github.com/aws/smithy-go"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambdalimits"
)

func TestOutcome(t *testing.T) {
	aws := func(code string) error { return fmt.Errorf("read: %w", &smithy.GenericAPIError{Code: code}) }
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"no error":                 {nil, Allowed},
		"nothing there to read":    {rows.ErrNoSettings, Allowed},
		"refused by DynamoDB":      {aws("AccessDeniedException"), Refused},
		"refused by S3":            {aws("AccessDenied"), Refused},
		"refused by rdk":           {fmt.Errorf("limit: %w", lambdalimits.ErrRefused), Refused},
		"another answer of AWS":    {aws("NoSuchKey"), Failed},
		"credentials that expired": {aws("ExpiredToken"), Failed},
		"no answer":                {errors.New("made up"), Failed},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Outcome(t.Context(), "made-up", tc.err); got != tc.want {
				t.Errorf("it is %q, not %q", got, tc.want)
			}
		})
	}
}
