package lambdalimits

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go/middleware"
	"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-sdk-go-v2/otelaws"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/embedded"
)

// trace gives each AWS call of the config a span: the service, the action, the Region, the
// status and the request's id. By itself, otelaws adds two things that can say who the
// caller is, and this leaves them out:
//
//   - names out of the request, such as those of the bucket, the table and the columns;
//   - as the status of the span, the error's text, in which AWS can quote a key or an ARN.
func trace(cfg *aws.Config) {
	otelaws.AppendMiddlewares(&cfg.APIOptions,
		otelaws.WithTracerProvider(quietProvider{}),
		otelaws.WithAttributeBuilder(func(context.Context, middleware.InitializeInput, middleware.InitializeOutput) []attribute.KeyValue {
			return nil
		}))
}

// quietProvider is the global tracer provider, whichever that is at the time of a call, with
// spans that do not take an error's text.
type quietProvider struct{ embedded.TracerProvider }

func (quietProvider) Tracer(name string, options ...oteltrace.TracerOption) oteltrace.Tracer {
	return quietTracer{name: name, options: options}
}

type quietTracer struct {
	embedded.Tracer
	name    string
	options []oteltrace.TracerOption
}

func (t quietTracer) Start(ctx context.Context, name string, options ...oteltrace.SpanStartOption) (context.Context, oteltrace.Span) {
	ctx, span := otel.GetTracerProvider().Tracer(t.name, t.options...).Start(ctx, name, options...)
	quiet := quietSpan{span}
	return oteltrace.ContextWithSpan(ctx, quiet), quiet
}

type quietSpan struct{ oteltrace.Span }

func (s quietSpan) SetStatus(code codes.Code, _ string) { s.Span.SetStatus(code, "") }

// RecordError does nothing. otelaws does not call it now, but a later version could.
func (quietSpan) RecordError(error, ...oteltrace.EventOption) {}
