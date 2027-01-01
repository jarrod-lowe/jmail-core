package clock

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/jarrod-lowe/jmail-core/internal/job"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/schedule"
)

// Hourly has the threads of every account looked at whose day has come. It doesn't matter if a run comes twice, as the second
// job finds nothing to do. If one account's job can't be sent, the others still are, and the error has AWS start it again.
func (h *Handler) Hourly(ctx context.Context, _ schedule.Run) error {
	accounts, err := users.Accounts(ctx, h.dynamo, h.table)
	if err != nil {
		return err
	}
	failed := 0
	var first error
	for _, account := range accounts {
		if err := h.send(ctx, job.Job{Task: job.TimeComes, Account: account}); err != nil {
			if failed++; first == nil {
				first = err
			}
		}
	}
	if first != nil {
		return fmt.Errorf("%d of %d jobs weren't sent, and the first because: %w", failed, len(accounts), first)
	}
	return nil
}

func (h *Handler) send(ctx context.Context, j job.Job) error {
	body, err := json.Marshal(j)
	if err != nil {
		return errors.New("a job can't be written as JSON")
	}
	_, err = h.queues.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: &h.queue, MessageBody: aws.String(string(body))})
	return err
}
