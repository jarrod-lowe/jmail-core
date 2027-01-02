package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/creating"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/registry"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
	"golang.org/x/sync/errgroup"
)

// What can be wrong with the type of a message, besides the reasons of package creating.
const (
	typeNotThere = "notThere"
	typeNoForm   = "noForm"
)

// CreateMessage answers POST /v1/accounts/{acct}/messages, with the message's ID and its thread as it is now.
func (h *Handler) CreateMessage(
	ctx context.Context, request api.CreateMessageRequest, caller limits.Limits,
) (api.CreateMessageReply, error) {
	saved, err := h.createMessage(ctx, request, caller)
	if err == nil {
		return api.CreateMessage200{CacheControl: api.CreateMessage200CacheControlNoStore, Body: saved}, nil
	}
	switch status, body := messageProblem(err); status {
	case http.StatusBadRequest:
		return api.CreateMessage400{Body: body}, nil
	case http.StatusForbidden:
		return api.CreateMessage403{Body: body}, nil
	case http.StatusNotFound:
		return api.CreateMessage404{Body: body}, nil
	case http.StatusConflict:
		return api.CreateMessage409{Body: body}, nil
	}
	return nil, err
}

func (h *Handler) createMessage(ctx context.Context, request api.CreateMessageRequest, caller limits.Limits) (api.SavedMessage, error) {
	var config, adding aws.Config
	var user users.User
	var manifest contract.Manifest
	group, reading := errgroup.WithContext(ctx)
	group.Go(func() (err error) {
		config, user, err = h.changing(reading, request.Acct, request.Caller, caller)
		return err
	})
	group.Go(func() (err error) {
		adding, err = caller.NewFiles(reading, request.Acct)
		return err
	})
	group.Go(func() error {
		types, err := caller.Manifests(reading)
		if err != nil {
			return err
		}
		manifest, err = registry.Read(reading, dynamodb.NewFromConfig(types), h.table, request.Body.Type)
		if errors.Is(err, registry.ErrNotRegistered) { // whoever has no such account hears of that first
			err = nil
		}
		return err
	})
	if err := group.Wait(); err != nil {
		return api.SavedMessage{}, err
	}
	written := writtenIn(request.Body.Fields)
	writing := writingOf(request.IdempotencyKey, user.ID, manifest, written)
	if request.Body.WantedThread != nil {
		writing.WantedThread = *request.Body.WantedThread
	}
	manifest.Type = request.Body.Type // for a repeat of a request from when it was there
	stored, err := intake.New(config, adding, h.table, h.bucket, request.Acct).Save(ctx, h.listeners(config), manifest, writing)
	if err != nil {
		return api.SavedMessage{}, err
	}
	thread, err := lists.ReadThread(ctx, dynamodb.NewFromConfig(config), h.table, request.Acct, stored.ThreadID)
	if err != nil {
		return api.SavedMessage{}, err
	}
	return api.SavedMessage{MessageId: stored.MessageID, Version: stored.Version, Thread: listed(thread)}, nil
}

// writingOf is what a user wrote for a message of a type, with why it can't be one, if it can't.
func writingOf(key, user string, of contract.Manifest, written creating.Written) intake.Writing {
	writing := intake.Writing{Key: key, User: user, Subject: written.SubjectText()}
	if written.Text != nil {
		writing.Text = written.Text.Value
	}
	if wrong := wrongIn(of, written); len(wrong) > 0 {
		writing.Refusal = &notWritten{wrong}
	}
	return writing
}

// notWritten is the error for a message that can't be saved as it was sent.
type notWritten struct{ mistakes []creating.Mistake }

func (*notWritten) Error() string { return "the message can't be saved like that" }

func writtenIn(fields api.WrittenFields) creating.Written {
	written := creating.Written{Subject: fields.Subject}
	if fields.Text != nil {
		written.Text = &creating.Text{Format: contract.Format(fields.Text.Format), Value: fields.Text.Value}
	}
	return written
}

// wrongIn gives all that is wrong with a message of a type, whose manifest is empty if there is no such type.
func wrongIn(of contract.Manifest, written creating.Written) []creating.Mistake {
	why := ""
	switch {
	case of.Type == "":
		why = typeNotThere
	case of.Compose == nil:
		why = typeNoForm
	default:
		if can, whyNot := creating.Can(of.Compose); !can {
			why = string(whyNot)
		}
	}
	if why != "" {
		return []creating.Mistake{{At: "/type", Why: why}}
	}
	return written.Check(of.Compose)
}

// messageProblem is the answer to a message that wasn't saved or changed for a reason that the client can do something about. For any other
// the status is 0.
func messageProblem(err error) (status int, body api.Error) {
	if wrong, ok := errors.AsType[*notWritten](err); ok {
		var fields []api.ErrorField
		for _, m := range wrong.mistakes {
			fields = append(fields, api.ErrorField{In: api.ErrorFieldInBody, Name: m.At, Why: &m.Why})
		}
		return http.StatusBadRequest, invalid(fields)
	}
	switch {
	case errors.Is(err, users.ErrNobody):
		return http.StatusForbidden, forbidden()
	case errors.Is(err, limits.ErrRefused), errors.Is(err, intake.ErrGone), errors.Is(err, intake.ErrNotThere):
		return http.StatusNotFound, notFound()
	case errors.Is(err, intake.ErrNotWritten):
		return http.StatusBadRequest, invalid([]api.ErrorField{{In: api.ErrorFieldInPath, Name: "message"}})
	case errors.Is(err, intake.ErrNewer):
		return http.StatusConflict, conflict(api.ErrorField{In: api.ErrorFieldInBody, Name: "/version"})
	case errors.Is(err, repeats.ErrKeyUsed):
		return http.StatusConflict, conflict(api.ErrorField{In: api.ErrorFieldInHeader, Name: "Idempotency-Key"})
	case errors.Is(err, commit.ErrConflict):
		return http.StatusConflict, conflict()
	}
	return 0, api.Error{}
}
