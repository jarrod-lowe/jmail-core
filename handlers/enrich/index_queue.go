package enrich

import (
	"context"
	"errors"
	"log/slog"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/enrich/limits"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/queue"
)

const messageStored = "message.stored"

// Index handles one commit that stored a message. So far it makes the account's search index if there is none, logs the
// message's ID and accepts it, as nothing is lost: what is stored can be indexed at any time.
//
// An event can come twice, and not in the order of the commits. The log has the text of the error, so it must not hold what
// is in the event.
func (h *Handler) Index(ctx context.Context, m queue.Message[Happened], caller limits.Limits) error {
	if m.Body.Account == "" || m.Body.Commit == "" {
		return errors.New("the event doesn't say which account or commit it is of")
	}
	var stored []string
	for _, event := range m.Body.Events {
		if event.Name != messageStored {
			continue // it is for others
		}
		if event.MessageID == "" {
			return errors.New("the event doesn't say which message was stored")
		}
		stored = append(stored, event.MessageID)
	}
	if len(stored) == 0 {
		return nil
	}
	if err := h.ensureIndex(ctx, m.Body.Account, caller); err != nil {
		return err
	}
	for _, message := range stored {
		slog.InfoContext(ctx, "a message to index", "message", message, "correlation_id", m.Body.CorrelationID)
	}
	return nil
}

// ensureIndex looks each time, and remembers nothing, so an index that was deleted comes back with the next message.
func (h *Handler) ensureIndex(ctx context.Context, account string, caller limits.Limits) error {
	config, err := caller.OneAccount(ctx)
	if err != nil {
		return err
	}
	settings, err := rows.ReadSettings(ctx, dynamodb.NewFromConfig(config), h.table, account)
	if err != nil {
		return err
	}
	made, err := searchindex.Ensure(ctx, s3vectors.NewFromConfig(config), h.bucket, account, settings.Language)
	if made {
		slog.InfoContext(ctx, "an account has its search index now")
	}
	return err
}
