package enrich

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/queue"
)

const messageStored = "message.stored"

// Index handles one commit that stored a message. So far it logs the message's ID and accepts it, as nothing is lost: what
// is stored can be indexed at any time.
//
// An event can come twice, and not in the order of the commits. The log has the text of the error, so it must not hold what
// is in the event.
func (h *Handler) Index(ctx context.Context, m queue.Message[Happened]) error {
	if m.Body.Account == "" || m.Body.Commit == "" {
		return errors.New("the event doesn't say which account or commit it is of")
	}
	for _, event := range m.Body.Events {
		if event.Name != messageStored {
			continue // it is for others
		}
		if event.MessageID == "" {
			return errors.New("the event doesn't say which message was stored")
		}
		slog.InfoContext(ctx, "a message to index", "message", event.MessageID, "correlation_id", m.Body.CorrelationID)
	}
	return nil
}
