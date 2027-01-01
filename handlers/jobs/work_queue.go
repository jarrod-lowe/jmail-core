package jobs

import (
	"context"
	"errors"
	"log/slog"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/job"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/timers"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/jobs/limits"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/queue"
)

// Work does one job, for the account that the message names. A job that comes twice, or that an error ended halfway, has only
// the rest to do. The log has the text of the error, so it must not hold what is in the message.
func (h *Handler) Work(ctx context.Context, m queue.Message[Job], caller limits.Limits) error {
	if m.Body.Account == "" {
		return errors.New("the message doesn't say which account it is for")
	}
	if m.Body.Task != job.TimeComes {
		return errors.New("there is no such task")
	}
	config, err := caller.OneAccount(ctx)
	if err != nil {
		return err
	}
	due, err := timers.New(dynamodb.NewFromConfig(config), h.table, m.Body.Account, h.listeners(config))
	if err != nil {
		return err
	}
	done, err := due.Come(ctx)
	if done > 0 {
		slog.InfoContext(ctx, "the time of some threads has come", "threads", done)
	}
	return err
}
