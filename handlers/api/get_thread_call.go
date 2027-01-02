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

// GetThread answers GET /v1/accounts/{acct}/threads/{thread}, with the thread, a page of its messages and maybe the bodies
// of some. It has the same answer for an account that isn't the caller's as for a thread that isn't there.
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
	thread, err := threads.Read(ctx, dynamodb.NewFromConfig(config), h.table, request.Acct, request.Thread, orEmpty(request.Before))
	if errors.Is(err, threads.ErrNotFound) {
		return api.GetThread404{Body: notFound()}, nil
	}
	if err != nil {
		return nil, err
	}

	space := room(maxThreadReply)
	reply := api.ReadThread{Thread: listed(thread.Thread), Messages: []api.Message{}, More: thread.More, Next: nextPage(thread.Next)}
	space.take(reply)
	space -= maxNext // it may still get a cursor
	for i, m := range thread.Messages {
		message := shown(m)
		// The first always fits, as a row of DynamoDB's can't be that long.
		if !space.take(message) && len(reply.Messages) > 0 {
			reply.More, reply.Next = true, nextPage(thread.Messages[i-1].Cursor())
			break
		}
		reply.Messages = append(reply.Messages, message)
	}
	if request.Content != nil {
		given := thread.Messages[:len(reply.Messages)]
		opened := threads.Opened(given, request.Before == nil)
		if err := h.addBodies(ctx, request.Acct, opened, given, reply.Messages, space, caller); err != nil {
			return nil, err
		}
	}
	return api.GetThread200{CacheControl: api.GetThread200CacheControlNoStore, Body: reply}, nil
}

// addBodies gives these messages their bodies, as far as there is space.
func (h *Handler) addBodies(
	ctx context.Context, account string, opened []int, from []threads.Message, to []api.Message, space room, caller limits.Limits,
) error {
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
		DeliveredTo: append([]string{}, m.DeliveredTo...), Seen: m.Seen, SenderVerified: api.MessageSenderVerified(m.SenderVerified),
		SenderKind: api.SenderKind(m.SenderKind), About: aboutOf(m.About),
		Suspect: m.Suspect, Truncated: m.Truncated, Lossy: m.Lossy, Files: make([]api.MessageFile, len(m.Files)),
		FileCount: m.FileCount, Content: api.MessageContent{Version: m.Version()}, CanChange: m.CanChange,
	}
	if !m.EditedAt.IsZero() {
		message.EditedAt = &m.EditedAt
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

func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func unlessEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
