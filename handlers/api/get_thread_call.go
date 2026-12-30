package api

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threads"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
	"golang.org/x/sync/errgroup"
)

// GetThread answers GET /v1/accounts/{acct}/threads/{thread}, with the thread, its newest messages and maybe the bodies of
// some. It has the same answer for an account that isn't the caller's as for a thread that isn't there.
func (h *Handler) GetThread(
	ctx context.Context, request api.GetThreadRequest, caller limits.Limits,
) (api.GetThreadReply, error) {
	config, err := caller.OneAccount(ctx, request.Acct)
	if errors.Is(err, limits.ErrRefused) {
		return api.GetThread404{Body: notFound()}, nil
	}
	if err != nil {
		return nil, err
	}
	thread, err := threads.Read(ctx, dynamodb.NewFromConfig(config), h.table, request.Acct, request.Thread)
	if errors.Is(err, threads.ErrNotFound) {
		return api.GetThread404{Body: notFound()}, nil
	}
	if err != nil {
		return nil, err
	}

	space := room(maxThreadReply)
	reply := api.ReadThread{Thread: listed(thread.Thread), Messages: []api.Message{}, More: thread.More}
	space.take(reply)
	for _, m := range thread.Messages {
		message := shown(m)
		// The first always fits, as a row of DynamoDB's can't be that long.
		if !space.take(message) && len(reply.Messages) > 0 {
			reply.More = true
			break
		}
		reply.Messages = append(reply.Messages, message)
	}
	if request.Content != nil {
		if err := h.addBodies(ctx, request.Acct, thread.Messages[:len(reply.Messages)], reply.Messages, space, caller); err != nil {
			return nil, err
		}
	}
	return api.GetThread200{CacheControl: api.GetThread200CacheControlNoStore, Body: reply}, nil
}

// addBodies gives the messages that somebody who opens the thread sees first their bodies, as far as there is space.
func (h *Handler) addBodies(
	ctx context.Context, account string, from []threads.Message, to []api.Message, space room, caller limits.Limits,
) error {
	opened := threads.Opened(from)
	if len(opened) == 0 {
		return nil
	}
	config, err := caller.StoredFiles(ctx, account)
	if err != nil {
		return err
	}
	client := s3.NewFromConfig(config)
	contents := make([]contract.Content, len(opened))
	group, ctx := errgroup.WithContext(ctx)
	for n, i := range opened {
		group.Go(func() (err error) {
			contents[n], err = threads.ReadContent(ctx, client, h.bucket, account, from[i])
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	for n, i := range opened {
		body, err := bodyOf(contents[n])
		if err != nil {
			return err
		}
		if space.take(body) {
			to[i].Content.Body = &body
		} else {
			to[i].Content.LeftOut = new(true)
		}
	}
	return nil
}

func notFound() api.Error {
	return api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindNotFound}}
}

func shown(m threads.Message) api.Message {
	message := api.Message{
		Id: m.ID, Type: m.Type, Direction: api.MessageDirection(m.Direction), SortAt: m.SortAt, Title: m.Title,
		Participants: make([]api.MessageParticipant, len(m.Participants)), ParticipantCount: m.ParticipantCount,
		DeliveredTo: append([]string{}, m.DeliveredTo...), Read: m.Read, SenderVerified: api.MessageSenderVerified(m.SenderVerified),
		Suspect: m.Suspect, Truncated: m.Truncated, Lossy: m.Lossy, Files: make([]api.MessageFile, len(m.Files)),
		FileCount: m.FileCount, Content: api.MessageContent{Version: m.Version()},
	}
	for i, p := range m.Participants {
		message.Participants[i] = api.MessageParticipant{
			Role: api.MessageParticipantRole(p.Role), Kind: p.Address.Kind, Value: p.Address.Value, Name: unlessEmpty(p.Name),
		}
	}
	for i, f := range m.Files {
		message.Files[i] = api.MessageFile{
			Id: f.ID, Role: api.MessageFileRole(f.Role), Name: unlessEmpty(f.Name), MediaType: f.MediaType,
			Charset: unlessEmpty(f.Charset), Size: f.Size,
		}
	}
	return message
}

func unlessEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
