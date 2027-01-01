// Package queue is the managed half of a function that handles queues. For each message
// that AWS hands the function it reads the body, finds out what the message may reach, and
// calls the user's method. It then tells SQS which messages failed, and when to try each of
// them again. rdk copies this package, byte for byte, into rdk-managed/ on every apply, so
// edits made there are lost; it is also a real package in rdk's own module so that it is
// compiled and unit tested here.
//
// Two rules hold everywhere in it. Nothing that is in a message is ever in the log: what is
// wrong is said with the names of the user's own type. And a message that was not handled for
// certain counts as failed, as SQS deletes the others.
package queue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"reflect"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

// ErrNotImplemented is what a method returns that is not written yet. The message counts as
// failed, so it is not lost.
var ErrNotImplemented = errors.New("not implemented")

// Message is one message, as the user's method gets it.
type Message[T any] struct {
	Body T
	// ID is SQS's own id of the message. It is the same on every try. A message that was sent
	// twice has two.
	ID string
	// SentAt is when it was sent.
	SentAt time.Time
	// Try is 1 the first time, and one more each time after that.
	Try int

	// The rest is for an event that came from an event bus. In a message that was sent to the queue in
	// any other way, all of them are empty.

	// Event is the event's name, and Change what happened to the row that it is about: added, changed,
	// removed or expired.
	Event, Change string
	// EventID is the same each time that this event comes, also if it is sent again from the bus. ID is not.
	EventID string
	// HappenedAt is when the row changed.
	HappenedAt time.Time
}

// Route is how the messages of one queue are handled. To and Limited make one.
type Route struct {
	handle func(ctx context.Context, m Message[string]) error
}

// To is a Route to a method of the user's.
func To[T any](method func(context.Context, Message[T]) error) Route {
	return Route{func(ctx context.Context, raw Message[string]) error {
		body, err := decode[T](raw.Body)
		if err != nil {
			return err
		}
		return method(ctx, Message[T]{body, raw.ID, raw.SentAt, raw.Try, raw.Event, raw.Change, raw.EventID, raw.HappenedAt})
	}}
}

// Limited is a Route to a method of a function with limits. read finds out what one message
// may reach, from its body. If it cannot, the method is not called.
func Limited[T, L any](read func(context.Context, T) (L, error), method func(context.Context, Message[T], L) error) Route {
	return To(func(ctx context.Context, m Message[T]) error {
		limits, err := read(ctx, m.Body)
		if err != nil {
			return &ownError{"its limits cannot be used", err.Error()} // the error never has the value
		}
		return method(ctx, m, limits)
	})
}

// ownError is why this package failed a message before the user's method got it. None of it
// comes from the message.
type ownError struct{ what, why string }

func (e *ownError) Error() string { return e.what + ": " + e.why }

// Wait hides a message for some seconds more, from now on. A function without limits has
// OwnWait, and one with limits a function of package lambdalimits, which has the credentials.
type Wait func(ctx context.Context, queueURL, receiptHandle string, seconds int32) error

// CallersVariable is the environment variable with what the function has to know of its
// queues: a JSON object, by the names of the definitions.
const CallersVariable = "RDK_CALLERS"

// settings is what that says of one queue.
type settings struct {
	Name  string `json:"name"` // in AWS
	Waits []int  `json:"waits_seconds"`
	route Route
	queue string // the definition's name, for the log
}

// Dispatcher handles the messages of one function.
type Dispatcher struct {
	queues map[string]settings // by the name in AWS
	wait   Wait
}

// New makes a Dispatcher, with a Route for each queue by its definition's name. The generated
// code calls it, once for each cold start.
func New(routes map[string]Route, wait Wait) (*Dispatcher, error) {
	var told map[string]settings
	text := os.Getenv(CallersVariable)
	if text == "" {
		return nil, fmt.Errorf("the environment variable %s is not set, and it has the waits of the function's queues", CallersVariable)
	}
	if err := json.Unmarshal([]byte(text), &told); err != nil {
		return nil, fmt.Errorf("the environment variable %s: %w", CallersVariable, err)
	}
	d := &Dispatcher{map[string]settings{}, wait}
	for name, s := range told {
		// One that is not known yet, or not any more, is not a reason to stop the others: AWS can
		// change the code and the variables one after the other.
		if route, ok := routes[name]; ok {
			s.route, s.queue = route, name
			d.queues[s.Name] = s
		}
	}
	return d, nil
}

// Handle handles the messages one after another. The error is always nil, as every message
// would then be tried again, those that are done too.
func (d *Dispatcher) Handle(ctx context.Context, event events.SQSEvent) (events.SQSEventResponse, error) {
	var out events.SQSEventResponse
	for _, record := range event.Records {
		if !d.one(ctx, record) {
			out.BatchItemFailures = append(out.BatchItemFailures, events.SQSBatchItemFailure{ItemIdentifier: record.MessageId})
		}
	}
	return out, nil
}

// one handles one message, and reports whether it is done. If not, it sets when the next try
// is.
func (d *Dispatcher) one(ctx context.Context, record events.SQSMessage) bool {
	message := Message[string]{Body: record.Body, ID: record.MessageId, SentAt: sentAt(record)}
	message.Try, _ = strconv.Atoi(record.Attributes["ApproximateReceiveCount"])
	message.Event, message.Change, message.EventID, message.HappenedAt = eventOf(record)
	name := record.EventSourceARN[strings.LastIndexByte(record.EventSourceARN, ':')+1:]
	q, ok := d.queues[name]
	if !ok {
		slog.ErrorContext(ctx, "the message failed: the function has no method for its queue", "queue_name", name, "message_id", message.ID)
		return false
	}
	log := slog.With("queue", q.queue, "message_id", message.ID, "try", message.Try, "tries", len(q.Waits)+1)
	if call(ctx, log, q.route, message) {
		return true
	}
	if message.Try < 1 || message.Try > len(q.Waits)+1 {
		return false // nobody knows
	}
	// After the last try there is nothing to wait for: SQS sets the message aside when it shows
	// it again, so it does that at once.
	seconds := 0
	if message.Try <= len(q.Waits) {
		seconds = q.Waits[message.Try-1]
	}
	if err := d.hide(ctx, record, name, int32(seconds)); err != nil {
		log.ErrorContext(ctx, "the wait for the next try could not be set, so the message comes back when the queue shows it again by itself", "wait_seconds", seconds, "error", err.Error())
	}
	return false
}

// call calls the user's method. A panic must not end the process, as the other messages of the
// call would then be tried again too.
func call(ctx context.Context, log *slog.Logger, route Route, message Message[string]) (done bool) {
	defer func() {
		if p := recover(); p != nil {
			log.ErrorContext(ctx, "the message failed: the method panicked", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			done = false
		}
	}()
	err := route.handle(ctx, message)
	var own *ownError
	switch {
	case err == nil:
		return true
	case errors.As(err, &own):
		log.ErrorContext(ctx, "the message failed: "+own.what, "error", own.why)
	case errors.Is(err, ErrNotImplemented):
		log.ErrorContext(ctx, "the message failed: the queue's method is not implemented")
	default:
		log.ErrorContext(ctx, "the message failed: the method returned an error", "error", fmt.Sprint(err))
	}
	return false
}

// eventOf is what the subscriber (the module's subscriber/) puts beside an event. Without all of it, or with a time that is none,
// the message is not from there, and it is empty.
func eventOf(record events.SQSMessage) (event, change, id string, at time.Time) {
	var is [4]string
	for i, name := range []string{"event", "change", "id", "time"} {
		a := record.MessageAttributes[name]
		if a.StringValue == nil || *a.StringValue == "" {
			return "", "", "", time.Time{}
		}
		is[i] = *a.StringValue
	}
	at, err := time.Parse(time.RFC3339, is[3])
	if err != nil {
		return "", "", "", time.Time{}
	}
	return is[0], is[1], is[2], at.UTC()
}

func sentAt(record events.SQSMessage) time.Time {
	ms, err := strconv.ParseInt(record.Attributes["SentTimestamp"], 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// waitTimeout is how long SQS gets to answer, so that the rest of the messages have their time.
const waitTimeout = 5 * time.Second

func (d *Dispatcher) hide(ctx context.Context, record events.SQSMessage, name string, seconds int32) error {
	ctx, cancel := context.WithTimeout(ctx, waitTimeout)
	defer cancel()
	parts := strings.Split(record.EventSourceARN, ":") // arn:<partition>:sqs:<region>:<account>:<name>
	if len(parts) != 6 {
		return errors.New("the message does not say which queue it is from")
	}
	endpoint, err := sqs.NewDefaultEndpointResolverV2().ResolveEndpoint(ctx, sqs.EndpointParameters{Region: &parts[3]})
	if err != nil {
		return errors.New("SQS has no address in the queue's Region")
	}
	if err := d.wait(ctx, endpoint.URI.JoinPath(url.PathEscape(parts[4]), url.PathEscape(name)).String(), record.ReceiptHandle, seconds); err != nil {
		return errors.New(reason(err))
	}
	return nil
}

// reason is the code of an error of AWS's, as its text can quote what was sent.
func reason(err error) string {
	var api interface{ ErrorCode() string }
	switch {
	case errors.As(err, &api):
		return "sqs:ChangeMessageVisibility: " + api.ErrorCode()
	case errors.Is(err, context.DeadlineExceeded):
		return "sqs:ChangeMessageVisibility: no answer in time"
	}
	return "sqs:ChangeMessageVisibility: there is no usable answer"
}

// decode reads a body. The error never has anything of the body, which encoding/json's own do.
func decode[T any](body string) (T, error) {
	var out T
	const what = "its body is not what its type says"
	if string(bytes.TrimSpace([]byte(body))) == "null" {
		return out, &ownError{what, "it is null"}
	}
	err := json.Unmarshal([]byte(body), &out)
	if err == nil {
		return out, nil
	}
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &typ):
		why := "a value does not fit its type"
		if typ.Type != nil {
			why = "a value does not fit the type " + typ.Type.String()
		}
		if field := knownPart(reflect.TypeFor[T](), typ.Field); field != "" {
			why = "in the field " + field + ", " + why
		}
		return out, &ownError{what, why}
	case errors.As(err, &syntax):
		return out, &ownError{what, fmt.Sprintf("it is not JSON, at byte %d", syntax.Offset)}
	}
	return out, &ownError{what, "a type in it refused a value"} // an UnmarshalJSON, whose error can have the value
}

// knownPart is the start of a path that is made of the names of fields only. The rest can be
// a key of a map, which the sender chose.
func knownPart(t reflect.Type, path string) string {
	var known []string
	for _, name := range strings.Split(path, ".") {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
			t = t.Elem()
		}
		if _, err := strconv.Atoi(name); err == nil && len(known) > 0 {
			continue // the place in a list
		}
		if t.Kind() != reflect.Struct {
			break
		}
		field, ok := fieldOf(t, name)
		if !ok {
			break
		}
		known, t = append(known, name), field.Type
	}
	return strings.Join(known, ".")
}

// fieldOf is the field that has a name in JSON.
func fieldOf(t reflect.Type, name string) (reflect.StructField, bool) {
	for _, f := range reflect.VisibleFields(t) {
		tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.IsExported() && (tag == name || tag == "" && f.Name == name) {
			return f, true
		}
	}
	return reflect.StructField{}, false
}
