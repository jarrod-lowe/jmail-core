package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// GetContent answers GET /v1/accounts/{acct}/messages/{message}/content/{version}, with what one message says. It has the
// same answer for an account that isn't the caller's as for a message or a version that isn't there.
func (h *Handler) GetContent(
	ctx context.Context, request api.GetContentRequest, caller limits.Limits,
) (api.GetContentReply, error) {
	config, err := caller.OneAccount(ctx, request.Acct)
	if errors.Is(err, limits.ErrRefused) {
		return api.GetContent404{Body: notFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	message, err := threads.ReadMessage(ctx, dynamodb.NewFromConfig(config), h.table, request.Acct, request.Message)
	if errors.Is(err, threads.ErrNotFound) || err == nil && message.Version() != request.Version {
		return api.GetContent404{Body: notFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	if config, err = caller.StoredFiles(ctx, request.Acct); err != nil {
		return nil, err
	}
	content, err := threads.ReadContent(ctx, s3.NewFromConfig(config), h.bucket, request.Acct, message)
	if err != nil {
		return nil, err
	}
	body, err := bodyOf(content)
	if err != nil {
		return nil, err
	}
	return api.GetContent200{CacheControl: api.GetContent200CacheControlNoStore, Body: cut(body, maxContentReply)}, nil
}

// bodyOf is the part of a content.json that is for clients.
func bodyOf(c contract.Content) (api.Body, error) {
	body := api.Body{Text: c.Display.Text, Html: unlessEmpty(c.Display.HTML), DetailSchema: unlessEmpty(c.DetailSchema)}
	if len(c.Detail) > 0 {
		if err := json.Unmarshal(c.Detail, &body.Detail); err != nil {
			return api.Body{}, errors.New("the detail of a stored content.json can't be read") // the cause could have a value in it
		}
	}
	return body, nil
}

// cut makes a body fit in a reply. The contract allows a few that don't, such as almost 1 MB of only <.
func cut(body api.Body, most int) api.Body {
	if sizeOf(body) <= most {
		return body
	}
	body.Html, body.Cut = nil, new(true)
	if sizeOf(body) > most {
		body.Detail, body.DetailSchema = nil, nil
	}
	for sizeOf(body) > most {
		body.Text = strings.ToValidUTF8(body.Text[:len(body.Text)/2], "") // without the half of a character
	}
	return body
}
