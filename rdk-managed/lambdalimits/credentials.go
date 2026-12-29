package lambdalimits

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
)

const (
	maxKept = 100
	margin  = time.Minute
)

// cache gets limited credentials from STS, and keeps them for the next invocation.
type cache struct {
	base aws.Config // it has no credentials
	sts  *sts.Client
	now  func() time.Time

	mu      sync.Mutex
	kept    map[string]*set
	pending map[string]*call
}

// set is the credentials of one caller.
type set struct {
	credentials aws.Credentials
	used        time.Time
}

// call is a call of STS that is not done. It has a context of its own, which ends when
// nobody waits for it any more: Lambda would else freeze it half done.
type call struct {
	waiting     int
	cancel      context.CancelFunc
	done        chan struct{}
	credentials aws.Credentials // these are set before done is closed
	err         error
}

func newCache(region string, own aws.Credentials, options []func(*sts.Options)) *cache {
	c := &cache{
		// Not config.LoadDefaultConfig: that looks for credentials.
		base: aws.Config{Region: region, HTTPClient: awshttp.NewBuildableClient()},
		now:  time.Now,
		kept: map[string]*set{}, pending: map[string]*call{},
	}
	trace(&c.base)
	// STS has an endpoint in each Region. The global one does not have GetScopedCredentials.
	c.sts = sts.NewFromConfig(c.withCredentials(own), options...)
	return c
}

// withCredentials returns the config with the credentials. They are in a function, as a
// print of the config then does not show them. The HTTP client is shared, so that the
// next invocation can use its connections.
func (c *cache) withCredentials(credentials aws.Credentials) aws.Config {
	cfg := c.base.Copy()
	cfg.APIOptions = slices.Clone(cfg.APIOptions)
	cfg.Credentials = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) { return credentials, nil })
	return cfg
}

// config returns a config with the credentials for the key, whose policy is given.
func (c *cache) config(ctx context.Context, key, policy string) (aws.Config, error) {
	credentials, err := c.credentials(ctx, key, policy)
	if err != nil {
		return aws.Config{}, err
	}
	return c.withCredentials(credentials), nil
}

func (c *cache) credentials(ctx context.Context, key, policy string) (aws.Credentials, error) {
	c.mu.Lock()
	if s := c.kept[key]; s != nil {
		if c.now().Before(s.credentials.Expires.Add(-margin)) {
			s.used = c.now()
			c.mu.Unlock()
			return s.credentials, nil
		}
		delete(c.kept, key)
	}
	p := c.pending[key]
	if p == nil {
		shared, cancel := context.WithCancel(context.WithoutCancel(ctx))
		p = &call{cancel: cancel, done: make(chan struct{})}
		c.pending[key] = p
		go c.run(shared, p, key, policy)
	}
	p.waiting++
	c.mu.Unlock()

	select {
	case <-p.done:
		return p.credentials, p.err
	case <-ctx.Done():
		c.mu.Lock()
		defer c.mu.Unlock()
		p.waiting--
		if p.waiting == 0 {
			p.cancel()
			c.forget(key, p)
		}
		return aws.Credentials{}, fmt.Errorf("get the limited credentials: %w", ctx.Err())
	}
}

// forget takes the call out of those that a caller can join. Another call may have its place
// already.
func (c *cache) forget(key string, p *call) {
	if c.pending[key] == p {
		delete(c.pending, key)
	}
}

func (c *cache) run(ctx context.Context, p *call, key, policy string) {
	defer p.cancel()
	p.credentials, p.err = c.fromSTS(ctx, policy)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forget(key, p)
	if p.err == nil {
		c.keep(key, p.credentials)
	}
	close(p.done)
}

// keep adds a set, and drops the one that was used longest ago if there are too many.
func (c *cache) keep(key string, credentials aws.Credentials) {
	c.kept[key] = &set{credentials, c.now()}
	if len(c.kept) <= maxKept {
		return
	}
	oldest := key
	for k, s := range c.kept {
		if s.used.Before(c.kept[oldest].used) {
			oldest = k
		}
	}
	delete(c.kept, oldest)
}

func (c *cache) fromSTS(ctx context.Context, policy string) (aws.Credentials, error) {
	// Without a duration they last as long as the function's own.
	out, err := c.sts.GetScopedCredentials(ctx, &sts.GetScopedCredentialsInput{Policy: &policy})
	if err != nil {
		return aws.Credentials{}, stsError(err)
	}
	got := out.Credentials
	if got == nil || aws.ToString(got.AccessKeyId) == "" || aws.ToString(got.SecretAccessKey) == "" || aws.ToString(got.SessionToken) == "" || got.Expiration == nil {
		return aws.Credentials{}, errors.New("sts:GetScopedCredentials: the answer has no whole set of credentials")
	}
	return aws.Credentials{
		AccessKeyID: *got.AccessKeyId, SecretAccessKey: *got.SecretAccessKey, SessionToken: *got.SessionToken,
		Source: "lambdalimits", CanExpire: true, Expires: *got.Expiration,
	}, nil
}

// stsError says what went wrong without AWS's own text, which can quote the policy, and so
// the caller's values. It does not wrap the error either, as that could then be logged.
func stsError(err error) error {
	status, request := 0, "none"
	if response, ok := errors.AsType[*awshttp.ResponseError](err); ok {
		status, request = response.HTTPStatusCode(), response.ServiceRequestID()
	}
	if api, ok := errors.AsType[smithy.APIError](err); ok {
		hint := ""
		if status == http.StatusForbidden {
			hint = ": the function's role has to allow this action"
		}
		return fmt.Errorf("sts:GetScopedCredentials: %s, status %d, request %s%s", api.ErrorCode(), status, request, hint)
	}
	// The network's errors hold the address, and not what was sent.
	if network, ok := errors.AsType[*url.Error](err); ok {
		return fmt.Errorf("sts:GetScopedCredentials: %s", network.Error())
	}
	if network, ok := errors.AsType[net.Error](err); ok {
		return fmt.Errorf("sts:GetScopedCredentials: %s", network.Error())
	}
	return fmt.Errorf("sts:GetScopedCredentials: there is no usable answer, status %d, request %s", status, request)
}
