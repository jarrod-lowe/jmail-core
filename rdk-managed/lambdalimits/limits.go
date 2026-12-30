// Package lambdalimits gives a Lambda's handler AWS credentials that can do only what the
// current caller may do. The function's role stays as wide as all its callers together
// need, and AWS STS narrows its credentials to one caller, with a policy that the caller's
// values are filled in to.
//
// The function's own credentials are out of reach of the user's code. Package launch, which
// is a program of its own, starts the function without them, and passes them to this package.
// The generated main calls TakeCredentials before anything else, and then New. This package
// has no way to give them away: that is on purpose, so do not add one.
//
// rdk copies this package, byte for byte, into rdk-managed/, so edits made there are lost.
// It is also a real package in rdk's own module, so that it is compiled and tested here.
package lambdalimits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// ErrRefused says that the caller has no value that the limit can use. Every other error is
// a failure of AWS or of the function. An HTTP caller should get a 403 for the first, and a
// 500 for the others.
var ErrRefused = errors.New("the caller is refused")

// Limit says what a caller may do.
type Limit struct {
	// Name is what errors call the limit.
	Name string
	// Policy is an IAM policy, in JSON, with placeholders in its texts:
	//
	//   - ${name} is the caller's value of that name, from Values.
	//   - ${env:NAME} is an environment variable, such as the ARN of a connection. It is
	//     read once, by New.
	//
	// IAM's own policy variables, such as ${aws:userid}, cannot be used.
	//
	// What is directly before and after a ${name} separates it from the rest, so a value
	// that holds one of those characters is refused. They cannot be a wildcard, a letter, a
	// digit or another placeholder: with those, one caller could reach what is another's.
	Policy string
	// Values are the values of the caller. Each has to be in the policy. With none, the limit is
	// the same for every caller.
	Values []Value
}

// Limiter makes the credentials of each caller, for one limit.
type Limiter[In any] struct {
	// A pointer, as a print of a Limiter then shows only an address.
	limiter *limiter
}

// New checks the limit, for a handler with the input In. Call it once, after TakeCredentials.
func New[In any](limit Limit) (*Limiter[In], error) {
	return newLimiter[In](limit, hidden.Load())
}

// newLimiter is New with the credentials given. The tests also give it another STS.
func newLimiter[In any](limit Limit, own *aws.Credentials, options ...func(*sts.Options)) (*Limiter[In], error) {
	policy, err := checked[In](limit, connectionValue)
	if err != nil {
		return nil, err
	}
	fail := func(text string) (*Limiter[In], error) { return nil, fmt.Errorf("limit %q: %s", limit.Name, text) }
	if own == nil {
		return fail("there are no credentials: main has to call TakeCredentials first")
	}
	region := os.Getenv("AWS_REGION")
	if region == "" {
		return fail("AWS_REGION is not set")
	}
	if n := policy.length(1); n > MaxPolicy {
		return fail(fmt.Sprintf("the policy is at least %d characters, and AWS allows %d", n, MaxPolicy))
	}
	return &Limiter[In]{&limiter{
		name: limit.Name, values: limit.Values, policy: policy,
		cache: newCache(region, *own, options),
	}}, nil
}

// Check is what New checks, but for what only a deployed function has: its credentials, and
// the variables of its connections. A project's tests call it.
func Check[In any](limit Limit) error {
	_, err := checked[In](limit, func(string) (string, error) { return "x", nil })
	return err
}

func checked[In any](limit Limit, variable func(name string) (string, error)) (*policy, error) {
	if limit.Name == "" {
		return nil, errors.New("a limit has no name")
	}
	policy, err := parsePolicy(limit.Policy, limit.Values, variable)
	if err != nil {
		return nil, fmt.Errorf("limit %q: %w", limit.Name, err)
	}
	for _, v := range limit.Values {
		if err := v.source.check(reflect.TypeFor[In]()); err != nil {
			return nil, fmt.Errorf("limit %q: value %q: %w", limit.Name, v.name, err)
		}
	}
	return policy, nil
}

// Longest is the most characters that the policy can have, if the variables of the
// connections have at most these. rdk apply calls it. The error says what is wrong with the
// policy, whatever its length.
func (l Limit) Longest(variables map[string]int) (int, error) {
	p, err := parsePolicy(l.Policy, l.Values, func(name string) (string, error) {
		n, ok := variables[name]
		if !ok {
			return "", fmt.Errorf("no connection gives the environment variable %s", name)
		}
		return strings.Repeat("x", n), nil
	})
	if err != nil {
		return 0, err
	}
	return p.length(maxValue), nil
}

// Caller is the caller of one invocation, whose values were found good. If the call's path does
// not have a variable that the limit needs, only Config says so.
type Caller struct {
	// A function, as every form of print shows only its address, and not the values.
	config func(context.Context) (aws.Config, error)
}

// Read reads the caller's values from the input, and checks them. It asks AWS nothing. The
// error is ErrRefused if the caller has no value that can be used. That the call's path has no
// such variable is no error here, as another call of the function can have it.
func (l *Limiter[In]) Read(ctx context.Context, in In) (*Caller, error) {
	key, policy, err := l.limiter.read(ctx, in)
	if _, ok := errors.AsType[*noVariableError](err); ok {
		err = fmt.Errorf("limit %q: %w", l.limiter.name, err)
		return &Caller{func(context.Context) (aws.Config, error) { return aws.Config{}, err }}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("limit %q: %w", l.limiter.name, err)
	}
	return &Caller{func(ctx context.Context) (aws.Config, error) {
		cfg, err := l.limiter.config(ctx, key, policy)
		if err != nil {
			return aws.Config{}, fmt.Errorf("limit %q: %w", l.limiter.name, err)
		}
		return cfg, nil
	}}, nil
}

// Config returns a config for AWS clients whose only credentials are the caller's. Use it
// for this invocation only: another has another caller.
func (c *Caller) Config(ctx context.Context) (aws.Config, error) {
	if c == nil || c.config == nil {
		return aws.Config{}, errors.New("there is no caller: only Read makes one")
	}
	return c.config(ctx)
}

type limiter struct {
	name   string
	values []Value
	policy *policy
	*cache
}

// read returns the caller's policy, and the key of its credentials in the cache. The error is a
// noVariableError only if nothing else is wrong.
func (l *limiter) read(ctx context.Context, in any) (key, policy string, err error) {
	values := make([]string, len(l.values))
	var absent error
	for i, v := range l.values {
		text, err := v.source.read(ctx, in)
		if _, ok := errors.AsType[*noVariableError](err); ok {
			absent = fmt.Errorf("value %q: %w", v.name, err)
			continue // a caller that is refused is refused all the same
		}
		if err == nil {
			err = l.policy.check(i, text)
		}
		if err != nil {
			return "", "", fmt.Errorf("value %q: %w", v.name, err)
		}
		values[i] = text
	}
	if absent != nil {
		return "", "", absent
	}
	policy, err = l.policy.fill(values)
	if err != nil {
		return "", "", err
	}
	// JSON, as with only a separator two callers' values could make one key.
	text, err := json.Marshal(values)
	if err != nil {
		return "", "", errors.New("the values cannot be a key")
	}
	return string(text), policy, nil
}

// refused is an ErrRefused with the reason. The reason must not hold the value.
func refused(reason string) error { return fmt.Errorf("%w: %s", ErrRefused, reason) }
