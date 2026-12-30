package deploytest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

// Login is a login for tests: one of a user pool's test_logins, which logs in as itself, as no
// person is there. The function that answers gets it as any other login, and its Subject is the
// app's ID, the same in each run.
//
// No secret that works is kept. The first request that needs the login makes a secret, gets a
// token with it, and deletes it. The token is for all requests of the run, and good for 15 minutes:
// a longer run gets another. It is never in a message.
type Login struct {
	name string
	app  loginApp
}

// loginApp is what the user pool's module says of a test login.
type loginApp struct {
	Pool   string `json:"pool_id"`
	Client string `json:"client_id"`
	URL    string `json:"login_url"`
}

// loginOff is what it says where the pool has no test logins.
const loginOff = "off"

// NewLogin is the test login whose data is in a variable. It skips the test where test logins
// are off, and when there is no environment to test. The name is for messages.
func NewLogin(t testing.TB, variable, name string) Login {
	t.Helper()
	v := value(t, variable)
	if v == loginOff {
		t.Skip("this needs the test login " + name + ", and test logins are off in this environment. A policy/user-pool can turn them on: allow_test_logins")
	}
	l, ok := newLogin(v, name)
	if !ok {
		t.Fatalf("%s does not say how to log in as %s: rdk and the deployment may not be of one version", variable, name)
	}
	return l
}

func newLogin(data, name string) (Login, bool) {
	l := Login{name: name}
	err := json.Unmarshal([]byte(data), &l.app)
	return l, err == nil && l.app.region() != "" && l.app.Client != "" && l.app.URL != ""
}

// region is in the ID of a pool: ap-southeast-2_AbCdEfGhI.
func (a loginApp) region() string {
	region, _, _ := strings.Cut(a.Pool, "_")
	return region
}

// token is one that is good for another minute at least.
func (l Login) token(ctx context.Context, logf func(string, ...any)) (string, error) {
	found, _ := tokens.LoadOrStore(l.app, &tokenOf{})
	// A test that ends must not leave a secret behind.
	token, err := found.(*tokenOf).get(context.WithoutCancel(ctx), l.app, logf)
	if err != nil {
		return "", fmt.Errorf("logging in as %s: %w", l.name, err)
	}
	return token, nil
}

// tokens has a tokenOf for each loginApp: all tests of a run share one token.
var tokens sync.Map

type tokenOf struct {
	mu    sync.Mutex // tests that run at once wait for the one that gets the token
	token string
	until time.Time
	err   error // the first is every test's, so that they do not all wait as long
}

func (o *tokenOf) get(ctx context.Context, app loginApp, logf func(string, ...any)) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil || o.token != "" && now().Before(o.until) {
		return o.token, o.err
	}
	var lasts time.Duration
	o.token = ""
	asked := now()
	if o.token, lasts, o.err = app.logIn(ctx, logf); o.err == nil {
		o.until = asked.Add(lasts - time.Minute)
	}
	return o.token, o.err
}

const (
	// leaveLimit is for new permissions of the role to count.
	leaveLimit = 2 * time.Minute
	// secretLimit is for a new secret to count, and with it the login address of a new pool.
	// Cognito keeps what it knows of an app for about two minutes after a login (measured), so
	// a run that comes that soon after another waits for the rest of them.
	secretLimit = 4 * time.Minute
	// staleAfter is more than any run keeps its secret: secretLimit, with the last request and
	// the deletion.
	staleAfter = 6 * time.Minute
	// turnLimit is more than that, so that a run which died does not fail the next.
	turnLimit    = 7 * time.Minute
	deletionTime = 40 * time.Second
)

// logIn gets a token: it makes a secret, uses it, and deletes it, whatever comes of it.
func (a loginApp) logIn(ctx context.Context, logf func(string, ...any)) (token string, lasts time.Duration, err error) {
	id, secret, err := a.addSecret(ctx, logf)
	if err != nil {
		return "", 0, err
	}
	defer func() {
		if gone := a.deleteSecret(ctx, id); gone != nil && err == nil {
			token, err = "", fmt.Errorf("the secret of this run could not be deleted, and the next run deletes it: %w", gone)
		}
	}()
	return a.ask(ctx, secret)
}

// addSecret makes a secret for this run. The app has one that nobody knows, and Cognito lets
// it have two. So if there are two already, another run has one, and this one waits for it.
// If that run died, nobody deletes its secret but the next one, which is this.
func (a loginApp) addSecret(ctx context.Context, logf func(string, ...any)) (id, secret string, err error) {
	leave, turn := newWait(leaveLimit), newWait(turnLimit)
	for told := false; ; {
		var made struct {
			ClientSecretDescriptor struct{ ClientSecretId, ClientSecretValue string }
		}
		_, err := a.cognito(ctx, "AddUserPoolClientSecret", "", &made)
		if err == nil {
			d := made.ClientSecretDescriptor
			if d.ClientSecretId == "" || d.ClientSecretValue == "" {
				return "", "", errors.New("AWS made a secret and did not give it")
			}
			return d.ClientSecretId, d.ClientSecretValue, nil
		}
		wait := &leave
		if isAWS(err, "LimitExceededException") {
			if gone, err := a.deleteStale(ctx); err != nil && !passes(err) {
				return "", "", err
			} else if err == nil && gone {
				logf("deleted the secret of a run that did not end well")
				continue
			}
			if wait = &turn; !told {
				told = true
				logf("another run is logging in, so this one waits for up to %s", turnLimit)
			}
		} else if !passes(err) {
			return "", "", err
		}
		if !wait.more(ctx) {
			return "", "", err
		}
	}
}

// deleteStale deletes the newer of two secrets, if it is so old that no run still uses it.
func (a loginApp) deleteStale(ctx context.Context) (bool, error) {
	var list struct {
		ClientSecrets []struct {
			ClientSecretId         string
			ClientSecretCreateDate float64 // in seconds
		}
	}
	at, err := a.cognito(ctx, "ListUserPoolClientSecrets", "", &list)
	if err != nil {
		return false, err
	}
	if len(list.ClientSecrets) < 2 {
		return false, nil // another run has just deleted its own, and the next try finds that out
	}
	newest := slices.MaxFunc(list.ClientSecrets, func(a, b struct {
		ClientSecretId         string
		ClientSecretCreateDate float64
	}) int {
		return int(a.ClientSecretCreateDate*1000) - int(b.ClientSecretCreateDate*1000)
	})
	if at.Sub(time.UnixMilli(int64(newest.ClientSecretCreateDate*1000))) < staleAfter {
		return false, nil
	}
	return true, a.deleteSecret(ctx, newest.ClientSecretId)
}

func (a loginApp) deleteSecret(ctx context.Context, id string) error {
	for wait := newWait(deletionTime); ; {
		_, err := a.cognito(ctx, "DeleteUserPoolClientSecret", id, nil)
		if err == nil || isAWS(err, "ResourceNotFoundException") {
			return nil
		}
		if !wait.more(ctx) {
			return err
		}
	}
}

// ask exchanges the secret for a token. A new secret takes a while to count, and so does the
// login address of a new pool, so whatever goes wrong is tried again.
func (a loginApp) ask(ctx context.Context, secret string) (string, time.Duration, error) {
	for wait := newWait(secretLimit); ; {
		token, lasts, err := a.askOnce(ctx, secret)
		if err == nil || !wait.more(ctx) {
			return token, lasts, err
		}
	}
}

func (a loginApp) askOnce(ctx context.Context, secret string) (string, time.Duration, error) {
	body := url.Values{"grant_type": {"client_credentials"}}.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, a.URL+"/oauth2/token", strings.NewReader(body))
	if err != nil {
		return "", 0, errors.New("the pool's login address is no address")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.SetBasicAuth(a.Client, secret)
	var answer struct {
		Token string `json:"access_token"`
		Lasts int    `json:"expires_in"`
		Error string `json:"error"`
	}
	status, _, err := do(request, &answer)
	switch {
	case err != nil:
		return "", 0, fmt.Errorf("no answer from the pool's login address: %w", err)
	case status != http.StatusOK:
		return "", 0, fmt.Errorf("the pool gives no token: %d %s", status, word(answer.Error))
	case answer.Token == "" || answer.Lasts <= 0:
		return "", 0, errors.New("the pool's answer has no token")
	}
	return answer.Token, time.Duration(answer.Lasts) * time.Second, nil
}

// cognitoURL is where the user pools of a region are managed.
var cognitoURL = func(region string) string {
	if strings.HasPrefix(region, "cn-") {
		return "https://cognito-idp." + region + ".amazonaws.com.cn/"
	}
	return "https://cognito-idp." + region + ".amazonaws.com/"
}

// cognito calls Cognito for the app, and returns AWS's own time. It signs the request here, so
// that a project needs no module more than for its other tests.
func (a loginApp) cognito(ctx context.Context, action, secretID string, into any) (time.Time, error) {
	in := map[string]string{"UserPoolId": a.Pool, "ClientId": a.Client}
	if secretID != "" {
		in["ClientSecretId"] = secretID
	}
	body, err := json.Marshal(in)
	if err != nil {
		return time.Time{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, cognitoURL(a.region()), bytes.NewReader(body))
	if err != nil {
		return time.Time{}, err
	}
	request.Header.Set("Content-Type", "application/x-amz-json-1.1")
	request.Header.Set("X-Amz-Target", "AWSCognitoIdentityProviderService."+action)
	cfg, err := loadConfig()
	if err != nil {
		return time.Time{}, fmt.Errorf("reading the AWS configuration: %w", err)
	}
	credentials, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("finding AWS credentials: %w", err)
	}
	hash := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(ctx, credentials, request, hex.EncodeToString(hash[:]), "cognito-idp", a.region(), time.Now()); err != nil {
		return time.Time{}, err
	}
	var answer json.RawMessage
	status, header, err := do(request, &answer)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s: no answer: %w", action, err)
	}
	at, err := http.ParseTime(header.Get("Date"))
	if err != nil {
		at = time.Now()
	}
	if status != http.StatusOK {
		var said struct {
			Type string `json:"__type"`
		}
		_ = json.Unmarshal(answer, &said)
		_, name, found := strings.Cut(said.Type, "#")
		if !found {
			name = said.Type
		}
		return at, &awsError{action: action, status: status, name: word(name)}
	}
	if into == nil {
		return at, nil
	}
	if json.Unmarshal(answer, into) != nil { // whose own words could have a part of the answer
		return at, fmt.Errorf("%s: the answer cannot be read", action)
	}
	return at, nil
}

// do sends a request and reads the answer. No error has any of the answer in it, as that can
// be a secret or a token, and anyone may be able to read the pipeline's log.
func do(request *http.Request, into any) (int, http.Header, error) {
	answer, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = answer.Body.Close() }()
	content, err := io.ReadAll(io.LimitReader(answer.Body, 1<<20))
	if err != nil {
		return 0, nil, err
	}
	_ = json.Unmarshal(content, into) // the callers look at what they need
	return answer.StatusCode, answer.Header, nil
}

// awsError is AWS's refusal, without its message, which has the account and the role.
type awsError struct {
	action string
	status int
	name   string
}

func (e *awsError) Error() string {
	text := fmt.Sprintf("%s: AWS answers %d %s", e.action, e.status, e.name)
	if e.name == "AccessDeniedException" {
		text += ": the role or person that runs this may not do it in the user pool"
	}
	return text
}

func isAWS(err error, names ...string) bool {
	var e *awsError
	return errors.As(err, &e) && slices.Contains(names, e.name)
}

// passes reports whether an error can go away by itself: new permissions take a while to
// count, and AWS can be busy.
func passes(err error) bool {
	var e *awsError
	return errors.As(err, &e) && (e.status >= http.StatusInternalServerError || isAWS(err, "AccessDeniedException", "TooManyRequestsException", "ThrottlingException", "ConcurrentModificationException"))
}

var aWord = regexp.MustCompile(`^[A-Za-z_]{1,60}$`)

// word is the name of an error if it looks like one, and else nothing.
func word(s string) string {
	if aWord.MatchString(s) {
		return s
	}
	return "(no reason that can be shown)"
}

// now and rest are the time, which a test of this package can replace.
var (
	now  = time.Now
	rest = sleep
)

// waiting is how long one thing may still take.
type waiting struct{ end time.Time }

func newWait(limit time.Duration) waiting { return waiting{now().Add(limit)} }

// more waits a little. It returns false if the time is up.
func (w waiting) more(ctx context.Context) bool {
	left := w.end.Sub(now())
	return left > 0 && rest(ctx, min(pause, left)) == nil
}
