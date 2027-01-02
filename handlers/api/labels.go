package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownlabels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// changeLabel makes a change to a label of the account, and gives the label as it then is.
func (h *Handler) changeLabel(
	ctx context.Context, account string, login httpapi.Login, caller limits.Limits, change func(*ownlabels.Changer) (ownlabels.Label, error),
) (api.Label, error) {
	config, user, err := h.changing(ctx, account, login, caller)
	if err != nil {
		return api.Label{}, err
	}
	client := dynamodb.NewFromConfig(config)
	label, err := change(ownlabels.New(client, h.table, account, user.ID, h.listeners(config)))
	if err != nil {
		return api.Label{}, err
	}
	return h.counted(ctx, client, account, label)
}

// counted is a label for a client, with what the months of its list add up to.
func (h *Handler) counted(ctx context.Context, client *dynamodb.Client, account string, l ownlabels.Label) (api.Label, error) {
	totals, err := lists.Sum(ctx, client, h.table, account, l.ID)
	if err != nil {
		return api.Label{}, err
	}
	label := api.Label{Id: api.LabelId(l.ID), Name: api.LabelText(l.Name), Total: totals.Total, Unseen: totals.Unseen}
	if !l.Deleted.IsZero() {
		label.Deleted = &l.Deleted
	}
	return label, nil
}

// labelProblem is the answer to a change of a label that failed for a reason that the client can do something about. For any
// other the status is 0.
func labelProblem(err error) (status int, body api.Error) {
	name := api.ErrorField{In: api.ErrorFieldInBody, Name: "/name"}
	switch {
	case errors.Is(err, ownlabels.ErrName):
		return http.StatusBadRequest, api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindInvalidRequest, Fields: []api.ErrorField{name}}}
	case errors.Is(err, users.ErrNobody):
		return http.StatusForbidden, forbidden()
	case errors.Is(err, limits.ErrRefused), errors.Is(err, ownlabels.ErrNone):
		return http.StatusNotFound, notFound()
	case errors.Is(err, ownlabels.ErrTaken):
		return http.StatusConflict, conflict(name)
	case errors.Is(err, repeats.ErrKeyUsed):
		return http.StatusConflict, conflict(api.ErrorField{In: api.ErrorFieldInHeader, Name: "Idempotency-Key"})
	case errors.Is(err, ownlabels.ErrTooMany):
		return http.StatusConflict, api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindOverQuota}}
	case errors.Is(err, commit.ErrConflict):
		return http.StatusConflict, conflict()
	}
	return 0, api.Error{}
}
