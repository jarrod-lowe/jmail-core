package enrich

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/aws/smithy-go"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/embed"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/enrich/limits"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/queue"
)

// The events of a message that is new or says something else now.
const (
	messageStored  = "message.stored"
	messageChanged = "message.changed"
)

// Index handles one commit that stored or changed a message: it puts that in the account's search index, which it makes if there is none,
// and marks it as indexed. If anything fails, the event comes again, and all of it is done again. That costs a little, and
// does no harm, as the same message always has the same vectors.
//
// An event can come twice, and not in the order of the commits. The log has the text of the error, so it must not hold what
// is in the event, or anything that the message says.
func (h *Handler) Index(ctx context.Context, m queue.Message[Happened], caller limits.Limits) error {
	if m.Body.Account == "" || m.Body.Commit == "" {
		return errors.New("the event doesn't say which account or commit it is of")
	}
	var stored []string
	for _, event := range m.Body.Events {
		if event.Name != messageStored && event.Name != messageChanged {
			continue // it is for others
		}
		if event.MessageID == "" {
			return errors.New("the event doesn't say which message it is about")
		}
		stored = append(stored, event.MessageID)
	}
	if len(stored) == 0 {
		return nil
	}
	a, err := h.open(ctx, m.Body.Account, caller)
	if err != nil {
		return err
	}
	for _, message := range stored {
		if err := a.add(ctx, message, m.Try > 1, slog.With("message", message, "correlation_id", m.Body.CorrelationID)); err != nil {
			return err
		}
	}
	return nil
}

// account is one account with its index, and clients that reach no other.
type account struct {
	*Handler
	id       string
	language string
	index    searchindex.Index
	vectors  *s3vectors.Client
	messages *dynamodb.Client
	files    *s3.Client
	models   *bedrockruntime.Client
}

// open looks each time that the index is there, and remembers nothing, so one that was deleted comes back with the next
// message.
func (h *Handler) open(ctx context.Context, id string, caller limits.Limits) (*account, error) {
	own, err := caller.OneAccount(ctx)
	if err != nil {
		return nil, err
	}
	settings, err := rows.ReadSettings(ctx, dynamodb.NewFromConfig(own), h.table, id)
	if err != nil {
		return nil, without("read an account's settings", err)
	}
	a := &account{Handler: h, id: id, language: settings.Language, vectors: s3vectors.NewFromConfig(own)}
	if a.index, err = searchindex.Ensure(ctx, a.vectors, h.indexes, id, a.language); err != nil {
		return nil, err
	}
	if a.index.New {
		slog.InfoContext(ctx, "an account has its search index now")
	}
	messages, err := caller.Messages(ctx)
	if err != nil {
		return nil, err
	}
	a.messages, a.files = dynamodb.NewFromConfig(messages), s3.NewFromConfig(messages)
	a.models = bedrockruntime.NewFromConfig(messages, func(o *bedrockruntime.Options) { o.Region = h.region })
	return a, nil
}

// add puts a message in the index as it is now. Two can do this at once with two versions of it. Whoever finds that it changed
// meanwhile does it again, so the last to finish leaves what it says now. One that fails may have put an older version there after
// another marked the newer one, so its next try doesn't go by the mark of a message that can change. Versions are told apart
// by their envelopes, as a message that is changed back has the same content as before.
func (a *account) add(ctx context.Context, id string, isRetry bool, log *slog.Logger) error {
	for again := false; ; again = true {
		message, err := threads.ReadMessage(ctx, a.messages, a.table, a.id, id)
		if errors.Is(err, threads.ErrNotFound) { // trying again wouldn't bring it back
			log.InfoContext(ctx, "a message to index is gone")
			return nil
		}
		if err != nil {
			return without("read a message", err)
		}
		if !again && !(isRetry && message.CanChange) {
			done, err := searchindex.Marked(ctx, a.messages, a.table, a.id, id, message.Envelope, !message.EditedAt.IsZero(), a.index)
			if err != nil {
				return err
			}
			if done { // and paid for
				log.InfoContext(ctx, "a message is indexed already")
				return nil
			}
		}
		if err := a.addVersion(ctx, message, log); err != nil {
			return err
		}
		if !message.CanChange {
			return nil
		}
		now, err := threads.ReadMessage(ctx, a.messages, a.table, a.id, id)
		if errors.Is(err, threads.ErrNotFound) || err == nil && now.Envelope == message.Envelope {
			return nil
		}
		if err != nil {
			return without("read a message again", err)
		}
	}
}

// addVersion puts one version of a message in the index, and removes what another left there.
func (a *account) addVersion(ctx context.Context, message threads.Message, log *slog.Logger) error {
	envelope, kind, content, err := a.read(ctx, message)
	if err != nil {
		return err
	}
	of := chunks.Of(envelope, content)
	texts := make([]string, len(of))
	for i, chunk := range of {
		texts[i] = chunk.Text
	}
	vectors, err := embed.Texts(ctx, a.models, a.model, texts)
	if err != nil {
		return err
	}
	if err := searchindex.Put(ctx, a.vectors, a.indexes, a.id, a.language, searchindex.Message{
		ID: message.ID, Type: kind, At: envelope.SortAt, Participants: envelope.Participants,
		Subject: content.Text.Subject, Text: content.Text.Full,
	}, of, vectors.Of); err != nil {
		return err
	}
	if !message.EditedAt.IsZero() {
		if err := searchindex.Remove(ctx, a.vectors, a.indexes, a.id, message.ID, chunks.Others(of, message.Vectors)); err != nil {
			return err
		}
	}
	if err := searchindex.Mark(
		ctx, a.messages, a.table, a.id, message.ID, message.Envelope, a.index, len(of), time.Now(),
	); err != nil {
		return err
	}
	log.InfoContext(ctx, "indexed a message", "vectors", len(of), "tokens", vectors.Tokens)
	return nil
}

// read gives the whole envelope, as the message's row has only the first of many recipients.
func (a *account) read(
	ctx context.Context, message threads.Message,
) (envelope contract.Envelope, kind string, content contract.Content, err error) {
	if kind, envelope, err = intake.StoredEnvelope(ctx, a.files, a.bucket, a.id, message.ID, message.Envelope); err != nil {
		return envelope, "", content, err
	}
	content, err = threads.ReadContent(ctx, a.files, a.bucket, a.id, message)
	return envelope, kind, content, err
}

// without leaves out the text of an error of AWS's, which can name what was asked for, and keeps its code.
func without(doing string, err error) error {
	if refused, ok := errors.AsType[smithy.APIError](err); ok {
		return fmt.Errorf("%s: AWS answered %s", doing, refused.ErrorCode())
	}
	return err
}
