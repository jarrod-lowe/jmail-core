// Package live is the managed half of live updates: the check of who may listen to a channel
// (this file and request.go), and the sending of messages (send.go). rdk copies this package,
// byte for byte, into rdk-managed/ on every apply, so edits made there are lost; it is also a
// real package in rdk's own module so that it is compiled and unit tested here.
//
// Two rules hold everywhere in it. Someone may listen only if everything says so: AWS takes the
// answer null for yes, so that is written only for an explicit Allow, and whatever goes wrong
// refuses. And the login token, the channel and the person are never in the log or in an error.
package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

// Answer says whether someone may listen.
type Answer int

const (
	// Refuse is the zero value, so that a forgotten answer refuses.
	Refuse Answer = iota
	// Allow lets the one who asks get every message of this channel, until their connection ends.
	Allow
)

// Listener is someone who asks to listen to a channel, as the user's method gets it.
type Listener[C any] struct {
	Login Login
	// Channel has a field for each of the channel's values. Whoever asks chose them.
	Channel C
}

// Login is who asks, as their login token says, which AWS and this package have checked.
// Nothing in it can be chosen by them.
type Login struct {
	// Issuer and Subject are who it is: the user pool, and the person in it. Only the two
	// together name one person, for good.
	Issuer, Subject string
	// Client is the ID of the app that the person logged in to.
	Client string
	// LoggedInAt is when the person last really logged in. An app that renews its token does
	// not change it. It is the zero time if the token does not say, which is long ago, so
	// time.Since(LoggedInAt) is then too long for any rule.
	LoggedInAt time.Time
}

// Response is what the function answers. The zero value refuses.
type Response struct{ allowed bool }

// refusal is all that the one who asks is told.
const refusal = `{"error":"not allowed"}`

// MarshalJSON writes null for yes, as AWS wants it, and an error for anything else.
func (r Response) MarshalJSON() ([]byte, error) {
	if r.allowed {
		return []byte("null"), nil
	}
	return []byte(refusal), nil
}

// Route is how the requests for one channel are checked. To and Limited make one.
type Route struct {
	values int
	ask    func(ctx context.Context, request Request, login Login, values []string) (Answer, error)
}

// To is a Route to a method of the user's, for a channel with that many values. channel makes
// the method's type of them.
func To[C any](values int, channel func([]string) C, method func(context.Context, Listener[C]) (Answer, error)) Route {
	return Route{values, func(ctx context.Context, _ Request, login Login, v []string) (Answer, error) {
		return method(ctx, Listener[C]{login, channel(v)})
	}}
}

// Limited is To for a function with limits. read finds out what the one who asks may reach. If
// it cannot, the method is not called. refused is the error by which it, or the method, says
// that they are refused, and that nothing is broken.
func Limited[C, L any](read func(context.Context, Request) (L, error), refused error, values int, channel func([]string) C, method func(context.Context, Listener[C], L) (Answer, error)) Route {
	return Route{values, func(ctx context.Context, request Request, login Login, v []string) (Answer, error) {
		limits, err := read(ctx, request)
		if err != nil {
			if errors.Is(err, refused) {
				return Refuse, &refusedError{"the limits: " + err.Error()} // the error never has the value
			}
			return Refuse, fmt.Errorf("its limits cannot be used: %w", err)
		}
		answer, err := method(ctx, Listener[C]{login, channel(v)}, limits)
		if errors.Is(err, refused) {
			return Refuse, &refusedError{"the method asked a limit for an id that is not theirs"}
		}
		return answer, err
	}}
}

// refusedError is why someone was refused. It is for the log only, and says nothing of who
// they are or what they asked for.
type refusedError struct{ why string }

func (e *refusedError) Error() string { return e.why }

// CallersVariable is the environment variable with what the function has to know of the live
// updates that it checks: a JSON object, by the name of the definition.
const CallersVariable = "RDK_CALLERS"

// settings is what that says.
type settings struct {
	Namespace string `json:"namespace"` // how each channel starts, without the slash
	Issuer    string `json:"issuer"`
	Scope     string `json:"scope"` // as a token has it
}

// Dispatcher checks each request to listen.
type Dispatcher struct {
	settings
	routes map[string]Route // by the channel's name in the definition
}

// New makes a Dispatcher for the definition with that name, with a Route for each channel. The
// generated code calls it, once for each cold start. Without what it has to know the function does
// not start, and AWS refuses everyone.
func New(definition string, routes map[string]Route) (*Dispatcher, error) {
	var told map[string]settings
	if err := json.Unmarshal([]byte(os.Getenv(CallersVariable)), &told); err != nil {
		return nil, fmt.Errorf("the environment variable %s does not say which logins to let in: %w", CallersVariable, err)
	}
	s := told[definition]
	if s.Namespace == "" || s.Issuer == "" || s.Scope == "" || strings.ContainsAny(s.Scope, " \t\n") {
		return nil, fmt.Errorf("the environment variable %s does not have the namespace, the issuer and the scope of %q", CallersVariable, definition)
	}
	return &Dispatcher{s, routes}, nil
}

// errFailed is what AWS gets when the check itself failed. AWS then refuses, and counts an error
// of the function, for which there is an alarm. The log has the cause.
var errFailed = errors.New("the check of who may listen failed: see the function's log")

// Handle checks one request. The error is for what is broken, and never for someone who is
// refused.
func (d *Dispatcher) Handle(ctx context.Context, request Request) (response Response, err error) {
	method := ""
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(ctx, "nobody may listen: the check panicked", "channel_name", method, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			response, err = Response{}, errFailed
		}
	}()
	name, route, login, values, err := d.accept(request)
	if err == nil {
		method = name
		var answer Answer
		if answer, err = route.ask(ctx, request, login, values); err == nil && answer == Allow {
			return Response{allowed: true}, nil
		}
		if err == nil {
			err = &refusedError{"the method says no"}
		}
	}
	var refused *refusedError
	if errors.As(err, &refused) {
		slog.WarnContext(ctx, "someone may not listen", "channel_name", method, "reason", refused.why)
		return Response{}, nil
	}
	slog.ErrorContext(ctx, "nobody may listen: the check returned an error", "channel_name", method, "error", fmt.Sprint(err))
	return Response{}, errFailed
}

// accept checks all that does not depend on the user's code: the request, the token, and the
// form of the channel.
func (d *Dispatcher) accept(request Request) (name string, route Route, login Login, values []string, err error) {
	refuse := func(why string) (string, Route, Login, []string, error) {
		return "", Route{}, Login{}, nil, &refusedError{why}
	}
	if request.unusable != "" {
		return refuse(request.unusable)
	}
	if request.operation != "SUBSCRIBE" {
		return refuse("it is not a request to listen")
	}
	claims := request.claims
	switch {
	case claims["token_use"] != "access": // an ID token is for the app, and is no leave to do anything
		return refuse("the token is not an access token")
	case claims["iss"] != d.Issuer:
		return refuse("the token is not of this project's user pool")
	case claims["sub"] == "":
		return refuse("the token does not say whose it is")
	case !slices.Contains(strings.Split(claims["scope"], " "), d.Scope):
		return refuse("the token does not have the scope")
	}
	at := request.segments
	if len(at) < 2 || request.namespace != d.Namespace || at[0] != d.Namespace {
		return refuse("the channel does not start as those of the definition do")
	}
	route, ok := d.routes[at[1]]
	if !ok {
		return refuse("the definition has no such channel")
	}
	values = at[2:]
	if len(values) != route.values || !allUsable(values) {
		return refuse("the channel does not have the definition's values")
	}
	return at[1], route, Login{Issuer: claims["iss"], Subject: claims["sub"], Client: claims["client_id"], LoggedInAt: timeOf(claims["auth_time"])}, slices.Clone(values), nil
}
