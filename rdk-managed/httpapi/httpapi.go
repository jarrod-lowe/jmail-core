// Package httpapi is the managed half of a function behind an AWS HTTP API. For each
// request it finds the call, checks who makes it and every value against the API's
// document, and gives the user's method typed values. It answers for the method if
// something is wrong. rdk copies this package, byte for byte, into rdk-managed/ on every
// apply, so edits made there are lost; it is also a real package in rdk's own module so
// that it is compiled and unit tested here.
//
// Two rules hold everywhere in it. Nothing that a caller sent is ever in an answer or in
// the log: what is wrong is said with the names that the document has. And what this
// package does not understand is refused, never let through.
package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ErrNotImplemented is what a method returns that is not written yet. The caller gets the
// status 501.
var ErrNotImplemented = errors.New("not implemented")

// Problem is why this package answers a request itself. None of it comes from the
// request, so all of it can be sent to the caller.
type Problem struct {
	Status int           // 400, 403, 404, 500 or 501
	Title  string        // of the status, such as Bad Request
	Detail string        // what is wrong, for a person; "" for a 500
	Fields []FieldDetail // of a 400: what is wrong with each value
}

// FieldDetail is what is wrong with one value of a request.
type FieldDetail struct {
	In     string `json:"in"`     // path, query, header or body
	Name   string `json:"name"`   // of the parameter, or the place in the body, such as /labels/0
	Detail string `json:"detail"` // such as: must be a string
}

// ProblemReply is a Problem in the project's own format.
type ProblemReply struct {
	ContentType string // application/problem+json if empty
	Body        any    // becomes JSON
}

// Problems puts a Problem in the project's own format.
type Problems interface {
	Problem(ctx context.Context, p Problem) ProblemReply
}

// Route is one call of the API.
type Route struct {
	// Name is the call's operationId, for the log.
	Name string
	Auth Auth
	// Scope is what a login token has to have, with the check Token, as the token says it.
	Scope string

	// Raw answers a call that takes the rest of the path. If it is set, only Name, Auth
	// and Scope count beside it, and nothing but the caller is checked. So it is never Open.
	Raw func(context.Context, *Input) (events.APIGatewayV2HTTPResponse, error)

	// Document is the answer to everybody: the API's published document, for which nobody is
	// checked. If it is set, only Name counts beside it.
	Document []byte

	Request    string // the name of the request's schema
	Parameters []Parameter
	Body       *Body // nil if the call takes none
	Call       func(context.Context, *Input) (Reply, error)
}

// Dispatcher answers the requests of one function.
type Dispatcher struct {
	routes   map[string]Route // by the routeKey of API Gateway, such as GET /labels/{id}
	schemas  Schemas
	problems Problems
	limit    Limiter
}

// Limiter finds out what the caller of a request may do, for a function with limits in its
// definition. It returns an ErrRefused if the caller has no value that the limits need.
type Limiter func(context.Context, events.APIGatewayV2HTTPRequest) (any, error)

// ErrRefused says that a caller is refused, by a Limiter. The caller gets a 403.
var ErrRefused = errors.New("the caller is refused")

// New makes a Dispatcher. The generated code calls it, once for each cold start, so schemas
// that do not compile stop the function there, and not at a request. limit is nil for a
// function without limits.
func New(problems Problems, schemas []byte, routes map[string]Route, limit Limiter) (*Dispatcher, error) {
	compiled, err := Compile(schemas)
	if err != nil {
		return nil, err
	}
	return &Dispatcher{routes, compiled, problems, limit}, nil
}

// route finds the call of a request. A call that takes any method can have one route in the API, such
// as ANY /files/{path+}, or one for each method, such as GET /files/{path+}. The document has it once.
func (d *Dispatcher) route(key string) (Route, bool) {
	if route, ok := d.routes[key]; ok {
		return route, true
	}
	_, path, _ := strings.Cut(key, " ")
	route, ok := d.routes["ANY "+path]
	return route, ok
}

// Handle answers one request. The error is always nil, as Lambda would show its text to
// the caller as a bare 500: every failure is logged, and becomes an answer.
func (d *Dispatcher) Handle(ctx context.Context, request events.APIGatewayV2HTTPRequest) (response events.APIGatewayV2HTTPResponse, _ error) {
	route, ok := d.route(request.RouteKey)
	if !ok {
		slog.WarnContext(ctx, "the API's document has no such call", "route_key", request.RouteKey)
		return d.problem(ctx, Problem{Status: http.StatusNotFound, Detail: "There is no such call."}), nil
	}
	if len(route.Document) > 0 { // before anything of the request is read, and any credentials are asked for
		return events.APIGatewayV2HTTPResponse{
			StatusCode: http.StatusOK,
			Headers:    map[string]string{"content-type": "application/json"},
			Body:       string(route.Document),
		}, nil
	}
	// A panic must not end the process, or show the caller anything.
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(ctx, "the call panicked", "call", route.Name, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			response = d.problem(ctx, Problem{Status: http.StatusInternalServerError})
		}
	}()

	in := &Input{Event: request, Method: request.RequestContext.HTTP.Method}
	var err error
	switch route.Auth {
	case Open:
		err = checkOpen(route, d.limit)
	case Token:
		in.Login, err = loginOf(route.Scope, request)
	default: // which refuses any Auth but IAM
		in.Caller, err = callerOf(route.Auth, request)
	}
	if err == nil && d.limit != nil {
		// Before anything else of the request is read, as for the check above.
		if in.Limits, err = d.limit(ctx, request); err != nil && !errors.Is(err, ErrRefused) {
			slog.ErrorContext(ctx, "the function's limits cannot be used", "call", route.Name, "error", err.Error())
			return d.problem(ctx, Problem{Status: http.StatusInternalServerError}), nil
		}
	}
	if err != nil {
		slog.WarnContext(ctx, "the caller was refused", "call", route.Name, "reason", err.Error())
		return d.problem(ctx, Problem{Status: http.StatusForbidden, Detail: "The caller is not allowed to make this call."}), nil
	}
	if route.Raw != nil {
		response, err = route.Raw(ctx, in)
	} else {
		response, err = d.call(ctx, route, in)
	}
	var refused *refusedError
	switch {
	case err == nil:
		return response, nil
	case errors.As(err, &refused):
		slog.WarnContext(ctx, "the request was refused", "call", route.Name, "detail", refused.detail, "fields", refused.fields)
		return d.problem(ctx, Problem{Status: http.StatusBadRequest, Detail: refused.detail, Fields: refused.fields}), nil
	case errors.Is(err, ErrNotImplemented):
		slog.ErrorContext(ctx, "the call is not implemented", "call", route.Name)
		return d.problem(ctx, Problem{Status: http.StatusNotImplemented, Detail: "This call is not implemented yet."}), nil
	default:
		slog.ErrorContext(ctx, "the call returned an error", "call", route.Name, "error", fmt.Sprint(err))
		return d.problem(ctx, Problem{Status: http.StatusInternalServerError}), nil
	}
}

func (d *Dispatcher) call(ctx context.Context, route Route, in *Input) (events.APIGatewayV2HTTPResponse, error) {
	if err := d.read(route, in); err != nil {
		return events.APIGatewayV2HTTPResponse{}, err
	}
	reply, err := route.Call(ctx, in)
	if err != nil {
		return events.APIGatewayV2HTTPResponse{}, err
	}
	return d.response(ctx, route, reply)
}

// problem is the answer to a request that no method answered. The project's own code
// makes its body, and if that fails too, the caller still gets the status.
func (d *Dispatcher) problem(ctx context.Context, p Problem) (response events.APIGatewayV2HTTPResponse) {
	p.Title = http.StatusText(p.Status)
	plain := func() events.APIGatewayV2HTTPResponse {
		return events.APIGatewayV2HTTPResponse{
			StatusCode: p.Status,
			Headers:    map[string]string{"content-type": "application/problem+json"},
			Body:       fmt.Sprintf(`{"status":%d,"title":%q}`, p.Status, p.Title),
		}
	}
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "the Problem method panicked", "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			response = plain()
		}
	}()
	reply := d.problems.Problem(ctx, p)
	body, err := json.Marshal(reply.Body)
	if err != nil {
		slog.ErrorContext(ctx, "what the Problem method returned cannot be JSON", "error", err.Error())
		return plain()
	}
	response = plain()
	response.Body = string(body)
	if reply.ContentType != "" {
		response.Headers["content-type"] = reply.ContentType
	}
	return response
}

// Reply is a method's answer, as the generated code hands it over.
type Reply struct {
	Status  int
	Range   int      // the first digit that Status has to have, if the document leaves the rest open; 0 for any
	Others  []int    // the statuses, and the first digits of ranges, that have a reply of their own in the document
	Schema  string   // the name of the reply's schema, with a field for each header and Body
	Headers []Header // of the document
	// ContentType is "" if there is no body. The body is Bytes if Body is nil.
	ContentType string
	Body        any
	Bytes       []byte
}

// Header is a header of a Reply. If Value is nil, of any type, the header is not there.
type Header struct {
	Name  string
	Field string // of the reply's struct in Go, and of its schema
	Value any
}

func (d *Dispatcher) response(ctx context.Context, route Route, reply Reply) (events.APIGatewayV2HTTPResponse, error) {
	out := events.APIGatewayV2HTTPResponse{StatusCode: reply.Status, Headers: map[string]string{}}
	if reply.Status < 200 || reply.Status > 599 || reply.Range != 0 && reply.Status/100 != reply.Range ||
		slices.Contains(reply.Others, reply.Status) || slices.Contains(reply.Others, reply.Status/100) {
		return out, fmt.Errorf("the reply has the status %d, which the API's document does not allow there", reply.Status)
	}
	schema := d.schemas[reply.Schema]
	if schema == nil {
		return out, errors.New("rdk: the reply has no schema")
	}
	fields, places := map[string]any{}, map[string]FieldDetail{"Body": {In: "body"}}
	for _, h := range reply.Headers {
		places[h.Field] = FieldDetail{In: "header", Name: h.Name}
		if !isNil(h.Value) {
			fields[h.Field] = h.Value
		}
	}
	if reply.Body != nil {
		fields["Body"] = reply.Body
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return out, fmt.Errorf("the reply cannot be JSON: %w", err)
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return out, errors.New("rdk: the reply cannot be read again")
	}
	value = fit(schema, value)
	if err := schema.Validate(value); err != nil {
		// It is sent all the same: a value that was stored before a rule was added to the
		// document would otherwise make the call fail for good.
		slog.ErrorContext(ctx, "the reply is not what the API's document says", "call", route.Name, "status", reply.Status, "fields", explain(schema, err, places))
	}
	sent, _ := value.(map[string]any)
	for _, h := range reply.Headers {
		if v, there := sent[h.Field]; there {
			if out.Headers[strings.ToLower(h.Name)], err = headerText(v); err != nil {
				return out, fmt.Errorf("the reply's header %s: %w", h.Name, err)
			}
		}
	}
	if reply.ContentType == "" {
		return out, nil
	}
	out.Headers["content-type"] = reply.ContentType
	if reply.Body == nil {
		out.Body, out.IsBase64Encoded = base64.StdEncoding.EncodeToString(reply.Bytes), true
		return out, nil
	}
	if raw, err = json.Marshal(sent["Body"]); err != nil {
		return out, errors.New("rdk: the reply cannot be written again")
	}
	out.Body = string(raw)
	return out, nil
}

// isNil reports whether a value is a nil of any type. Not only pointers have one: the type
// of an optional header with the format byte is []byte.
func isNil(value any) bool {
	switch v := reflect.ValueOf(value); v.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Pointer, reflect.Slice, reflect.Map:
		return v.IsNil()
	default:
		return false
	}
}

// headerText is a text, number or boolean as a header has it.
func headerText(value any) (string, error) {
	text := fmt.Sprint(value)
	// A line break would let what is in the value become a header of its own.
	if strings.ContainsFunc(text, func(c rune) bool { return c < ' ' && c != '\t' || c == 0x7f }) {
		return "", errors.New("it has a line break or another control character")
	}
	return text, nil
}
