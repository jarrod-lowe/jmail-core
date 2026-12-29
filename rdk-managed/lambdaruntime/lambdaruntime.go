// Package lambdaruntime is the managed half of a rdk Lambda: it sets up
// logging and tracing, starts the Lambda runtime, and calls into the user's
// handler. rdk copies this package, byte for byte, into rdk-managed/ on every
// apply, so edits made there are lost; it is also a real package in rdk's own
// module so that it is compiled and unit tested here.
package lambdaruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-lambda-go/lambda/messages"
	"github.com/aws/aws-lambda-go/lambdacontext"
	"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-lambda-go/otellambda"
	"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-lambda-go/otellambda/xrayconfig"
	"go.opentelemetry.io/contrib/propagators/aws/xray"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

// Handler is what the user's code implements for one Lambda. The definition's
// input and output types become In and Out.
type Handler[In, Out any] interface {
	Handle(ctx context.Context, in In) (Out, error)
}

// Start sets up slog and OpenTelemetry, calls newHandler once per cold start,
// then serves invocations through the handler. It does not return: the Lambda
// runtime ends the process when it stops (lambda.Start logs fatally on
// failure). A failure during start-up is logged and ends the process with a
// non-zero status, which Lambda reports as an init error. It never panics: a
// stack trace in the log would bury the one line that says what went wrong.
func Start[In, Out any](newHandler func(context.Context) (Handler[In, Out], error)) {
	slog.SetDefault(slog.New(newLogHandler(os.Stdout))) // also what the log package writes, as INFO
	log.SetOutput(&libraryLog{next: log.Writer()})
	ctx := context.Background()

	err := serve(ctx, newHandler) // it returns only with an error
	slog.ErrorContext(ctx, "lambda start-up failed", "error", err)
	os.Exit(1)
}

// serve returns only an error: lambda.Start does not come back.
func serve[In, Out any](ctx context.Context, newHandler func(context.Context) (Handler[In, Out], error)) error {
	tp, err := xrayconfig.NewTracerProvider(ctx)
	if err != nil {
		return fmt.Errorf("create tracer provider: %w", err)
	}
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(xray.Propagator{})

	invoke, err := prepare(ctx, newHandler)
	if err != nil {
		return err
	}
	lambda.Start(otellambda.InstrumentHandler(invoke, xrayconfig.WithRecommendedOptions(tp)...))
	return errors.New("lambda runtime returned unexpectedly")
}

// prepare runs newHandler, once, and returns the function that serves each
// invocation. It is the seam the unit tests drive: it needs neither the Lambda
// runtime API nor a tracer provider. A newHandler failure is returned, wrapped,
// rather than panicking.
func prepare[In, Out any](ctx context.Context, newHandler func(context.Context) (Handler[In, Out], error)) (func(context.Context, In) (Out, error), error) {
	h, err := newHandler(ctx)
	if err != nil {
		return nil, fmt.Errorf("create handler: %w", err)
	}
	if h == nil {
		// A typed-nil pointer inside the interface is not caught here; a nil
		// interface is the mistake a constructor makes by returning early.
		return nil, errors.New("lambdaruntime: New returned a nil handler")
	}
	return func(ctx context.Context, in In) (Out, error) {
		out, err := h.Handle(ctx, in)
		if err != nil {
			reported := asReported(err)
			// Text, not the error itself: slog would let the error choose what to show.
			slog.ErrorContext(ctx, "the handler returned an error", "error", reported.Message, "error_type", reported.Type)
			if l, ok := log.Writer().(*libraryLog); ok {
				l.expect(reported)
			}
		}
		// The handler's own error goes back to the runtime unchanged: Lambda
		// reports its type and message, and wrapping would change both.
		return out, err
	}, nil
}

// asReported is what the Lambda library makes of an error that the handler returned. The
// caller gets it, as JSON.
func asReported(err error) messages.InvokeResponse_Error {
	if e, ok := err.(messages.InvokeResponse_Error); ok { //nolint:errorlint // the library does not unwrap it either
		return e
	}
	t := reflect.TypeOf(err)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return messages.InvokeResponse_Error{Message: err.Error(), Type: t.Name()}
}

// libraryLog is what the log package writes to. The Lambda library logs each error that
// it gives to a caller there, as JSON in a plain line: without a level, and without the
// ids, as it has no context to give. So prepare logs an error that the handler returned,
// and this leaves out the library's line, if it is what prepare expects, byte for byte. Of a
// panic, or an input that is not what the definition says, there is only the library's line,
// and this makes it an error. Every other line stays as it is.
type libraryLog struct {
	next     io.Writer
	mu       sync.Mutex
	expected []string // the library's lines that are still to come
}

func (l *libraryLog) expect(reported messages.InvokeResponse_Error) {
	// The line will be another if the function changed how the log package writes. And only
	// the library's line has the stack trace.
	if log.Flags() != 0 || log.Prefix() != "" || len(reported.StackTrace) > 0 {
		return
	}
	line, err := json.Marshal(reported)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expected = append(l.expected, string(line)+"\n")
}

func (l *libraryLog) Write(line []byte) (int, error) {
	l.mu.Lock()
	i := slices.Index(l.expected, string(line))
	if i >= 0 {
		l.expected = slices.Delete(l.expected, i, i+1)
	}
	l.mu.Unlock()
	if i >= 0 {
		return len(line), nil
	}
	// The function's own flags and prefix, if any, are before the JSON.
	var reported messages.InvokeResponse_Error
	start := max(bytes.IndexByte(line, '{'), 0)
	if json.Unmarshal(line[start:], &reported) != nil || reported.Type == "" {
		return l.next.Write(line)
	}
	slog.Error(strings.TrimSuffix(string(line), "\n"))
	return len(line), nil
}

// newLogHandler is a JSON slog handler that adds the request id and trace id
// found in the context. They are looked up per record, not once, because the
// handler is installed as the process-wide default before any request exists.
// Callers must use the *Context logging functions (slog.InfoContext) for the
// ids to appear; the plain ones pass a background context.
func newLogHandler(w io.Writer) slog.Handler {
	return contextHandler{slog.NewJSONHandler(w, nil)}
}

type contextHandler struct{ slog.Handler }

func (h contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if lc, ok := lambdacontext.FromContext(ctx); ok && lc.AwsRequestID != "" {
		r.AddAttrs(slog.String("request_id", lc.AwsRequestID))
	}
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		r.AddAttrs(slog.String("trace_id", sc.TraceID().String()))
	}
	return h.Handler.Handle(ctx, r)
}

// WithAttrs and WithGroup must keep the wrapper, or a logger derived with
// slog.With would silently lose the ids.
func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{h.Handler.WithAttrs(attrs)}
}

func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{h.Handler.WithGroup(name)}
}
