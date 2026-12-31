// Package sending is what the relay does with a table's changes. It sends the events that they give
// to the buses. What a bus refuses waits in a queue and is tried again, and what nothing can be
// done with goes to another queue, with an alarm.
//
// No log line has anything that is in a row.
package sending

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridgev2"
	"github.com/aws/aws-sdk-go-v2/service/eventbridgev2/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/smithy-go"
	"rdk.invalid/table-relay/rows"
)

// Bus is what the relay needs of EventBridge.
type Bus interface {
	PutRawEvents(context.Context, *eventbridgev2.PutRawEventsInput, ...func(*eventbridgev2.Options)) (*eventbridgev2.PutRawEventsOutput, error)
}

// Queues is what it needs of SQS.
type Queues interface {
	SendMessageBatch(context.Context, *sqs.SendMessageBatchInput, ...func(*sqs.Options)) (*sqs.SendMessageBatchOutput, error)
	ChangeMessageVisibilityBatch(context.Context, *sqs.ChangeMessageVisibilityBatchInput, ...func(*sqs.Options)) (*sqs.ChangeMessageVisibilityBatchOutput, error)
}

// Relay is one table's.
type Relay struct {
	Settings rows.Settings
	Places   Places
	Bus      Bus
	Queues   Queues
	Log      *slog.Logger
	Now      func() time.Time
}

// Places is what is not the same in every environment.
type Places struct {
	// Buses has the ARN of each bus, by the name of its definition.
	Buses map[string]string
	// KeepTrying is for how many minutes to try to reach the bus, by <bus>/<event>. An event that
	// is not in it has DefaultKeepTrying.
	KeepTrying map[string]int
	// The URLs of the queues.
	Waiting, Unsent string
}

// DefaultKeepTrying is a day, in minutes.
const DefaultKeepTrying = 24 * 60

const (
	// maxEntries and maxBytes are what one call takes:
	// https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-quota.html
	maxEntries = 100
	maxBytes   = 1 << 20

	// MaxEvent is the largest event, in bytes. It is a little less than a bus and SQS take, so that
	// each event that can go to the bus can also wait for it, with all that the queue needs.
	MaxEvent = 1_000_000

	contentType = "application/json"
)

// The time that is kept, at the end of a call of the function, for the queues, and for the answer.
const (
	forQueues = 20 * time.Second
	forAnswer = 2 * time.Second
)

// Response tells Lambda what to give the relay again. A stream's records come again from the first
// that failed, and of a queue's messages only those that failed.
type Response struct {
	Failures []Failure `json:"batchItemFailures"`
}

// Failure is one record, by its sequence number, or one message, by its id.
type Failure struct {
	ID string `json:"itemIdentifier"`
}

// event is one event, as it waits in a queue.
type event struct {
	Bus    string `json:"bus,omitempty"`
	Name   string `json:"event,omitempty"`
	Change string `json:"change,omitempty"`
	ID     string `json:"id,omitempty"`
	Time   string `json:"time,omitempty"`
	// Data is what the bus gets, byte for byte. Without it this is only a note of something that
	// can't be sent, and Record says where in the stream it was.
	Data   json.RawMessage `json:"data,omitempty"`
	Record string          `json:"record,omitempty"`

	reason string // why it can't be sent, for an attribute of the message
	from   int    // which of the records or messages it is of
}

func (e event) metadata() map[string]string {
	return map[string]string{"event": e.Name, "change": e.Change, "id": e.ID, "time": e.Time}
}

func (e event) size() int {
	n := len(e.Data)
	for k, v := range e.metadata() {
		n += len(k) + len(v)
	}
	return n
}

// Handle takes what Lambda reads from the table's stream, or from the queue of waiting events.
func (r *Relay) Handle(ctx context.Context, raw json.RawMessage) (Response, error) {
	var call struct{ Records []json.RawMessage }
	if json.Unmarshal(raw, &call) != nil || len(call.Records) == 0 {
		return Response{}, errors.New("the call has no records")
	}
	var first struct {
		Source string `json:"eventSource"`
	}
	_ = json.Unmarshal(call.Records[0], &first)
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(time.Minute) // and not r.Now, as a context goes by the real clock
	}
	// What a bus does not take in its time still has to reach a queue.
	toBus, done := context.WithDeadline(ctx, deadline.Add(-forQueues))
	defer done()
	toQueue, done := context.WithDeadline(ctx, deadline.Add(-forAnswer))
	defer done()
	switch first.Source {
	case "aws:dynamodb":
		return r.stream(toBus, toQueue, call.Records)
	case "aws:sqs":
		return r.waiting(toBus, toQueue, call.Records)
	}
	return Response{}, errors.New("the call is neither from a table's stream nor from a queue")
}

// stream sends the events that a table's changes give.
func (r *Relay) stream(toBus, toQueue context.Context, records []json.RawMessage) (Response, error) {
	var send, never []event
	missing := map[string]int{} // by the event and the field
	for i, raw := range records {
		events, err := r.eventsOf(raw, missing)
		if err != nil {
			note := noteOf(raw, err.Error())
			r.Log.Error("a change of the table can't be read, so it gives no event", "problem", note.reason, "record", note.Record)
			events = []event{note}
		}
		for _, e := range events {
			e.from = i
			switch {
			case e.reason != "":
				never = append(never, e)
			case len(e.Data) > MaxEvent:
				r.Log.Error("an event is too large to send", "event", e.Name, "bytes", len(e.Data), "limit", MaxEvent, "id", e.ID)
				e.Data, e.reason, e.Record = nil, "too-large", noteOf(raw, "").Record
				never = append(never, e)
			default:
				send = append(send, e)
			}
		}
	}
	r.logMissing(missing)
	failed := append(r.queue(toQueue, r.Places.Waiting, r.toBuses(toBus, send)), r.queue(toQueue, r.Places.Unsent, never)...)
	if len(failed) == 0 {
		return Response{}, nil
	}
	first := failed[0].from
	for _, e := range failed {
		first = min(first, e.from)
	}
	number := sequenceOf(records[first])
	if number == "" {
		return Response{}, errors.New("a record has no sequence number, and its event reached neither the bus nor a queue")
	}
	r.Log.Error("events reached neither the bus nor a queue, so the stream gives them again", "events", len(failed))
	return Response{Failures: []Failure{{number}}}, nil
}

// eventsOf is the events that one change gives. A record that is not as expected must not stop those
// after it, so even a panic is an error here.
func (r *Relay) eventsOf(raw json.RawMessage, missing map[string]int) (out []event, err error) {
	defer func() {
		if recover() != nil { // what it says could be of the row
			out, err = nil, errors.New("rdk's relay has a mistake that this record brings out")
		}
	}()
	record, err := rows.Read(raw)
	if err != nil {
		return nil, err
	}
	what, _ := record.What() // Read has checked both
	at, _ := record.Time()
	for _, e := range r.Settings.Events {
		if !e.Wants(what, record) {
			continue
		}
		data, without := e.Write(record)
		for _, field := range without {
			missing[e.Name+"\x00"+field]++
		}
		// The same for the same change, however often it comes.
		out = append(out, event{Bus: e.Bus, Name: e.Name, Change: what, ID: record.EventID + "-" + e.Name, Time: at, Data: data})
	}
	return out, nil
}

func (r *Relay) logMissing(missing map[string]int) {
	for _, what := range sortedKeys(missing) {
		name, field, _ := strings.Cut(what, "\x00")
		r.Log.Info("a field was not in the row, so the event does not have it", "event", name, "field", field, "events", missing[what])
	}
}

// noteOf says where a record is in the stream, and nothing of what is in it.
func noteOf(raw json.RawMessage, problem string) event {
	var where struct {
		ID     json.RawMessage `json:"eventID"`
		Stream json.RawMessage `json:"eventSourceARN"`
	}
	_ = json.Unmarshal(raw, &where)
	text := func(raw json.RawMessage) string {
		var s string
		_ = json.Unmarshal(raw, &s)
		return s
	}
	return event{ID: text(where.ID), Record: text(where.Stream) + " " + sequenceOf(raw), reason: problem}
}

func sequenceOf(raw json.RawMessage) string {
	var record struct {
		Change struct {
			Sequence string `json:"SequenceNumber"`
		} `json:"dynamodb"`
	}
	_ = json.Unmarshal(raw, &record) // the rest of it can be wrong
	return record.Change.Sequence
}

// toBuses sends each event to its bus, and returns those that a bus did not take.
func (r *Relay) toBuses(ctx context.Context, events []event) (refused []event) {
	byBus := map[string][]event{}
	for _, e := range events {
		byBus[e.Bus] = append(byBus[e.Bus], e)
	}
	for _, bus := range sortedKeys(byBus) {
		left := byBus[bus]
		arn := r.Places.Buses[bus]
		if arn == "" { // the code and its settings are not deployed in the same moment
			r.Log.Warn("the relay does not know the bus, so its events wait", "bus", bus, "events", len(left))
			refused = append(refused, left...)
			continue
		}
		for len(left) > 0 {
			n, size := 0, 0
			for n < len(left) && n < maxEntries && (n == 0 || size+left[n].size() <= maxBytes) {
				size += left[n].size()
				n++
			}
			not, tryMore := r.put(ctx, bus, arn, left[:n])
			refused = append(refused, not...)
			left = left[n:]
			if !tryMore {
				refused = append(refused, left...)
				break
			}
		}
	}
	return refused
}

// put is one call, and returns what the bus did not take. tryMore is false if the bus could not be
// reached at all, or takes no more for now.
func (r *Relay) put(ctx context.Context, bus, arn string, events []event) (refused []event, tryMore bool) {
	in := &eventbridgev2.PutRawEventsInput{EventBusArn: &arn}
	for _, e := range events {
		in.Entries = append(in.Entries, types.PutRawEventsRequestEntry{
			Data: e.Data, Metadata: e.metadata(), SystemMetadata: &types.PutRawEventsSystemMetadata{ContentType: aws.String(contentType)},
		})
	}
	out, err := r.Bus.PutRawEvents(ctx, in)
	var invalid *types.InvalidInputException
	switch {
	case errors.As(err, &invalid) && len(events) > 1:
		// AWS refused all of it for something in one of them.
		half := len(events) / 2
		refused, tryMore = r.put(ctx, bus, arn, events[:half])
		if !tryMore {
			return append(refused, events[half:]...), false
		}
		more, tryMore := r.put(ctx, bus, arn, events[half:])
		return append(refused, more...), tryMore
	case err != nil:
		r.Log.Warn("the bus took none of the events of a call, so they wait", "bus", bus, "events", len(events), "problem", problemOf(err))
		return events, invalid != nil
	case len(out.Entries) != len(events):
		r.Log.Warn("the bus did not say what it took, so the events wait", "bus", bus, "events", len(events))
		return events, true
	}
	codes := map[string]int{}
	for i, result := range out.Entries {
		if code := aws.ToString(result.ErrorCode); code != "" {
			codes[code]++
			refused = append(refused, events[i])
		}
	}
	for _, code := range sortedKeys(codes) {
		r.Log.Warn("the bus refused events, so they wait", "bus", bus, "events", codes[code], "problem", code)
	}
	return refused, true
}

// problemOf is an error of AWS for the log: its code, and never its text, which can have some of what
// was sent.
func problemOf(err error) string {
	var api smithy.APIError
	if errors.As(err, &api) {
		return api.ErrorCode()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "no answer in time"
	}
	inner := err
	for next := errors.Unwrap(inner); next != nil; next = errors.Unwrap(inner) {
		inner = next
	}
	return fmt.Sprintf("no answer (%T)", inner)
}
