package sending

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

const (
	// maxMessages is how many one call takes, and all of them together can have maxBytes:
	// https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/quotas-messages.html
	maxMessages = 10
	// forAttribute is more than the attribute with the reason has.
	forAttribute = 200
	reasonKey    = "reason"
)

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

// message is the event as text. What a bus gets stays as it is, byte for byte.
func (e event) message() string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(e) // cannot fail: it is texts, and JSON that was read or written before
	return string(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}

// queue puts events in a queue, and returns those that it did not take.
func (r *Relay) queue(ctx context.Context, url string, events []event) (failed []event) {
	var bodies []string
	for _, e := range events {
		bodies = append(bodies, e.message())
	}
	for start := 0; start < len(events); {
		n, size := 0, 0
		in := &sqs.SendMessageBatchInput{QueueUrl: &url}
		for start+n < len(events) && n < maxMessages {
			body, e := bodies[start+n], events[start+n]
			if size += len(body) + forAttribute; n > 0 && size > maxBytes {
				break
			}
			entry := types.SendMessageBatchRequestEntry{Id: aws.String(strconv.Itoa(n)), MessageBody: &body}
			if e.reason != "" {
				entry.MessageAttributes = map[string]types.MessageAttributeValue{reasonKey: {DataType: aws.String("String"), StringValue: aws.String(clip(e.reason))}}
			}
			in.Entries = append(in.Entries, entry)
			n++
		}
		sent := events[start : start+n]
		start += n
		out, err := r.Queues.SendMessageBatch(ctx, in)
		if err != nil {
			r.Log.Error("a queue took none of the messages of a call", "messages", n, "problem", problemOf(err))
			failed = append(failed, sent...)
			continue
		}
		took := map[string]bool{}
		for _, ok := range out.Successful {
			took[aws.ToString(ok.Id)] = true
		}
		for i, e := range sent {
			if !took[strconv.Itoa(i)] {
				failed = append(failed, e)
			}
		}
		for _, no := range out.Failed {
			r.Log.Error("a queue refused a message", "problem", aws.ToString(no.Code))
		}
	}
	return failed
}

func clip(s string) string { return s[:min(len(s), forAttribute-50)] }

// waiting tries again to send the events that a bus refused.
func (r *Relay) waiting(toBus, toQueue context.Context, records []json.RawMessage) (Response, error) {
	type message struct {
		ID         string `json:"messageId"`
		Receipt    string `json:"receiptHandle"`
		Body       string `json:"body"`
		Attributes struct {
			Sent string `json:"SentTimestamp"`
		} `json:"attributes"`
	}
	messages := make([]message, len(records))
	var send, never []event
	for i, raw := range records {
		if json.Unmarshal(raw, &messages[i]) != nil || messages[i].ID == "" {
			return Response{}, errNoMessage
		}
		e, err := waitingEvent(messages[i].Body)
		if err != nil {
			r.Log.Error("a message is not a whole event, so nobody can send it", "id", e.ID)
			e.reason, e.from = "not-an-event", i
			never = append(never, e)
			continue
		}
		e.from = i
		send = append(send, e)
	}
	refused := r.toBuses(toBus, send)
	var later []types.ChangeMessageVisibilityBatchRequestEntry
	var response Response
	fail := func(from int) { response.Failures = append(response.Failures, Failure{messages[from].ID}) }
	for _, e := range refused {
		wait := r.wait(e, messages[e.from].Attributes.Sent)
		if wait <= 0 {
			r.Log.Error("the bus did not take an event for as long as the policy says, so it goes to the queue of unsent events", "event", e.Name, "bus", e.Bus, "id", e.ID)
			e.reason = "bus-refused"
			never = append(never, e)
			continue
		}
		fail(e.from) // so that Lambda does not delete it
		later = append(later, types.ChangeMessageVisibilityBatchRequestEntry{
			Id: aws.String(strconv.Itoa(e.from)), ReceiptHandle: &messages[e.from].Receipt, VisibilityTimeout: int32(wait / time.Second), //nolint:gosec // an hour at most
		})
	}
	for _, e := range r.queue(toQueue, r.Places.Unsent, never) {
		fail(e.from) // it comes again once its time in the queue is over
	}
	for some := range slices.Chunk(later, maxMessages) {
		// If this fails, the messages come back after the queue's own time instead.
		if _, err := r.Queues.ChangeMessageVisibilityBatch(toQueue, &sqs.ChangeMessageVisibilityBatchInput{QueueUrl: &r.Places.Waiting, Entries: some}); err != nil {
			r.Log.Warn("waiting events come back at another time than planned", "events", len(some), "problem", problemOf(err))
		}
	}
	return response, nil
}

var errNoMessage = plainError("a message is not in the form that SQS has")

type plainError string

func (e plainError) Error() string { return string(e) }

// waitingEvent reads a message. An event that is not whole must not go to a bus: AWS sets aside what has
// not all of the metadata, once a queue wants it.
func waitingEvent(body string) (event, error) {
	var e event
	if json.Unmarshal([]byte(body), &e) != nil {
		// Whatever it is, it is kept, as a text.
		text, _ := json.Marshal(body)
		return event{Data: text}, plainError("not JSON")
	}
	if e.Bus == "" || e.Name == "" || e.Change == "" || e.ID == "" || e.Time == "" || len(e.Data) == 0 {
		return e, plainError("not whole")
	}
	return e, nil
}

// steps are how long an event waits, by how long it has waited in all. So the tries are 1, 5, 15 and
// 60 minutes apart, and then each hour.
var steps = []struct{ until, wait time.Duration }{
	{time.Minute, time.Minute},
	{6 * time.Minute, 5 * time.Minute},
	{21 * time.Minute, 15 * time.Minute},
}

// wait is how long the event waits for the next try, and 0 if its time is over. sent is when it came
// to the queue, in milliseconds since 1970.
func (r *Relay) wait(e event, sent string) time.Duration {
	ms, err := strconv.ParseInt(sent, 10, 64)
	if err != nil {
		return time.Hour // SQS always has it. The queue's own limit of tries ends this.
	}
	minutes, ok := r.Places.KeepTrying[e.Bus+"/"+e.Name]
	if !ok {
		minutes = DefaultKeepTrying
	}
	waited := r.Now().Sub(time.UnixMilli(ms))
	left := time.Duration(minutes)*time.Minute - waited
	if left < time.Second {
		return 0
	}
	wait := time.Hour
	for _, s := range steps {
		if waited < s.until {
			wait = s.wait
			break
		}
	}
	return min(wait, left)
}
