package deploytest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
)

// Client sends requests to one API. The code that rdk makes for a definition has one for
// each API that it connects to, with a method for each call.
type Client struct {
	t        testing.TB
	url      string
	unsigned bool
	once     bool
	login    *Login
}

// NewClient is a client for the API whose address is in a variable. It skips the test when
// there is no environment to test.
func NewClient(t testing.TB, variable string) Client {
	t.Helper()
	return Client{t: t, url: strings.TrimSuffix(value(t, variable), "/")}
}

// Unsigned is a client whose requests are not signed and have no login token, so AWS has to
// refuse them, unless anyone may make the call.
func (c Client) Unsigned() Client {
	c.unsigned = true
	return c
}

// LoggedInAs is a client that sends a token of a test login with each call that takes one. It
// signs the others as before.
func (c Client) LoggedInAs(login Login) Client {
	c.login = &login
	return c
}

// WithoutRetry is a client that takes AWS's first answer. The others send a request again for
// up to two minutes while AWS itself refuses it, as leave that was just given takes a while
// to count. Use this one for a signed request that AWS should refuse, or one with the token of
// a login that lacks the scope.
func (c Client) WithoutRetry() Client {
	c.once = true
	return c
}

// Request is one request, as the code for a call describes it.
type Request struct {
	Call   string // for messages
	Method string
	Path   string // as the API's document has it, such as /labels/{id}
	// Variables are the values of the path's variables, by name.
	Variables map[string]string
	Query     url.Values
	Header    http.Header
	// Body is sent as it is if it is a []byte, and in JSON if it is anything else but nil.
	Body any
	// ContentType is the body's, unless Header has one.
	ContentType string
	// Login says that the call takes a login token, and not a signature.
	Login bool
	// Open says that anyone may make the call, so no client signs it or sends a token.
	Open bool
}

// timeout is a little more than the longest that API Gateway lets a function take.
const timeout = 35 * time.Second

var client = &http.Client{
	Timeout: timeout,
	// A redirect is the API's own answer.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Send sends a request, and fails the test if there is no answer.
func (c Client) Send(r Request) *Reply {
	c.t.Helper()
	path, err := r.path()
	if err != nil {
		c.t.Fatalf("%s: %v", r.Call, err)
	}
	body, err := r.body()
	if err != nil {
		c.t.Fatalf("%s: cannot write the body as JSON: %v", r.Call, err)
	}
	if r.Login && !c.unsigned && c.login == nil {
		c.t.Fatalf("%s: the call takes a login token: use the client's LoggedInAs, with one of the test logins that the definition connects to, or Unsigned", r.Call)
	}
	ctx := c.t.Context()
	for again := false; ; again = true {
		token := ""
		if r.Login && !c.unsigned {
			// Each time, as it could be a new one by now.
			if token, err = c.login.token(ctx, c.t.Logf); err != nil {
				c.t.Fatalf("%s: %v", r.Call, err)
			}
		}
		reply, err := c.send(ctx, r, path, body, token)
		if err != nil {
			c.t.Fatalf("%s: no answer to %s %s: %v", r.Call, r.Method, r.Path, err)
		}
		reply.t, reply.retried = c.t, again
		if c.unsigned && !r.Open || c.once || !reply.refused() {
			return reply
		}
		if !again {
			c.t.Logf("%s: AWS refused the request. It can take a while for new permissions to count, so it is sent again for up to %s", r.Call, patience.limit)
		}
		if !patience.wait(ctx) {
			return reply
		}
	}
}

func (c Client) send(ctx context.Context, r Request, path string, body []byte, token string) (*Reply, error) {
	address := c.url + path
	if len(r.Query) > 0 {
		// A signature is over %20, and a + for a space can be read as either.
		address += "?" + strings.ReplaceAll(r.Query.Encode(), "+", "%20")
	}
	request, err := http.NewRequestWithContext(ctx, r.Method, address, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for name, values := range r.Header {
		for _, v := range values {
			request.Header.Add(name, v)
		}
	}
	if r.Body != nil && r.ContentType != "" && request.Header.Get("Content-Type") == "" {
		request.Header.Set("Content-Type", r.ContentType)
	}
	switch {
	case c.unsigned, r.Open:
	case r.Login:
		request.Header.Set("Authorization", "Bearer "+token)
	default:
		if err := sign(ctx, request, body); err != nil {
			return nil, err
		}
	}
	answer, err := reach(request, func(why error) {
		c.t.Logf("%s: the API's name is not ready everywhere yet (%v), so nothing was sent. It is tried again for up to %s", r.Call, why, patience.limit)
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = answer.Body.Close() }()
	content, err := io.ReadAll(answer.Body)
	if err != nil {
		return nil, fmt.Errorf("reading the answer: %w", err)
	}
	return &Reply{Status: answer.StatusCode, Header: answer.Header, Body: content,
		call: r.Call, head: r.Method == http.MethodHead, unsigned: c.unsigned, login: r.Login, open: r.Open}, nil
}

// reach sends a request, and again while it never gets as far as the API: a new name is in DNS and at
// all of API Gateway's servers only after a while. Until then one can answer with a certificate for its own
// name, and the next connection can find such a server after others were right (measured). This says why
// once. Any other error is final, as the API could have got the request, and done what it asks.
func reach(request *http.Request, say func(why error)) (*http.Response, error) {
	for first := true; ; first = false {
		answer, err := client.Do(request)
		if err == nil || !neverSent(err) {
			return answer, err
		}
		if first {
			say(err)
		}
		if !patience.wait(request.Context()) {
			return nil, fmt.Errorf("%w. The API's name may not be ready yet, as a new one takes a while: run the tests again in some minutes. If that does not help, see that its record and its certificate are right", err)
		}
		if request.GetBody != nil {
			if request.Body, err = request.GetBody(); err != nil {
				return nil, err
			}
		}
	}
}

// neverSent reports whether a request failed before any of it was sent, as there is no such name, or as the
// server's certificate is for another.
func neverSent(err error) bool {
	var name *net.DNSError
	var certificate x509.HostnameError
	return errors.As(err, &name) && name.IsNotFound || errors.As(err, &certificate)
}

// path is the request's path with its variables filled in.
func (r Request) path() (string, error) {
	parts := strings.Split(r.Path, "/")
	for i, part := range parts {
		name, isVariable := strings.CutPrefix(part, "{")
		if !isVariable {
			continue
		}
		name, rest := strings.CutSuffix(strings.TrimSuffix(name, "}"), "+")
		v := r.Variables[name]
		if v == "" {
			return "", fmt.Errorf("the request has no value for %s, which is in the path", part)
		}
		if !rest {
			parts[i] = url.PathEscape(v)
			continue
		}
		segments := strings.Split(v, "/") // {path+} takes any number of them
		for j := range segments {
			segments[j] = url.PathEscape(segments[j])
		}
		parts[i] = strings.Join(segments, "/")
	}
	return strings.Join(parts, "/"), nil
}

func (r Request) body() ([]byte, error) {
	switch b := r.Body.(type) {
	case nil:
		return nil, nil
	case []byte:
		return b, nil
	default:
		return json.Marshal(b)
	}
}

// loadConfig finds the credentials once. In the pipeline they are those of the role that rdk
// made for the definition, and on a laptop the person's own.
var loadConfig = sync.OnceValues(func() (aws.Config, error) {
	return config.LoadDefaultConfig(context.Background())
})

func sign(ctx context.Context, request *http.Request, body []byte) error {
	cfg, err := loadConfig()
	if err != nil {
		return fmt.Errorf("reading the AWS configuration: %w", err)
	}
	credentials, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return fmt.Errorf("finding AWS credentials: %w", err)
	}
	region := regionOf(request.URL.Hostname())
	if region == "" {
		region = cfg.Region
	}
	if region == "" {
		return errors.New("the API's address does not say which region it is in, and AWS_REGION is not set")
	}
	hash := sha256.Sum256(body)
	return v4.NewSigner().SignHTTP(ctx, credentials, request, hex.EncodeToString(hash[:]), "execute-api", region, time.Now())
}

// regionOf is the region in the name of an API's host, as a person's own configuration can
// have another: <id>.execute-api.<region>.amazonaws.com. It is "" for any other name.
func regionOf(host string) string {
	parts := strings.Split(host, ".")
	if len(parts) < 5 || parts[1] != "execute-api" {
		return ""
	}
	return parts[2]
}

// patience is shared by all tests of a run, so that a role which never gets its permissions
// costs two minutes, and not two for each test. So does a name that never gets ready.
var patience = &waiter{limit: 2 * time.Minute, now: time.Now, sleep: sleep}

type waiter struct {
	limit time.Duration
	now   func() time.Time
	sleep func(context.Context, time.Duration) error

	mu    sync.Mutex
	since time.Time // of the first request that was refused, or never sent
}

const pause = 3 * time.Second

// wait waits a little. It returns false if the time is up.
func (w *waiter) wait(ctx context.Context) bool {
	w.mu.Lock()
	if w.since.IsZero() {
		w.since = w.now()
	}
	left := w.limit - w.now().Sub(w.since)
	w.mu.Unlock()
	return left > 0 && w.sleep(ctx, min(pause, left)) == nil
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
