package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

const (
	localPort = "8765"
	localHost = "localhost:" + localPort
	// Cognito compares these two with the ones in rdk/people.yaml, letter by letter.
	returnTo = "http://" + localHost + "/callback"
	logOutTo = "http://" + localHost + "/done"
)

var errStopped = errors.New("stopped")

// cognito is the login service, for one client of it.
type cognito struct {
	addresses
	http *http.Client
}

func (o outside) cognito(a addresses) cognito {
	return cognito{a, o.client(15 * time.Second)}
}

func (o outside) client(limit time.Duration) *http.Client {
	return &http.Client{
		Transport: o.transport,
		Timeout:   limit,
		// What it sends is secret, so it goes nowhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c cognito) oauth() *oauth2.Config {
	return &oauth2.Config{
		ClientID: c.ClientID,
		Endpoint: oauth2.Endpoint{
			AuthURL:   c.LoginURL + "/oauth2/authorize",
			TokenURL:  c.LoginURL + "/oauth2/token",
			AuthStyle: oauth2.AuthStyleInParams, // it has no secret
		},
		RedirectURL: returnTo,
		Scopes:      []string{"jmail-core/api"},
	}
}

func (c cognito) loginLink(state, verifier string) string {
	return c.oauth().AuthCodeURL(state, oauth2.S256ChallengeOption(verifier))
}

// logoutLink logs the browser out of the login pages, and then goes to our last page.
func (c cognito) logoutLink() string {
	return c.LoginURL + "/logout?" + url.Values{"client_id": {c.ClientID}, "logout_uri": {logOutTo}}.Encode()
}

// exchange turns the code that the browser brought into a refresh token.
func (c cognito) exchange(ctx context.Context, code, verifier string) (string, error) {
	token, err := c.oauth().Exchange(context.WithValue(ctx, oauth2.HTTPClient, c.http), code, oauth2.VerifierOption(verifier))
	if refused, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		return "", refusal(refused.ErrorCode, refused.Response.StatusCode)
	}
	if err != nil {
		return "", errors.New(failure(ctx, "Cognito", err))
	}
	if token.RefreshToken == "" {
		return "", errors.New("Cognito gave no refresh token")
	}
	return token.RefreshToken, nil
}

// errLoginEnded is that Cognito doesn't take a refresh token any more.
var errLoginEnded = errors.New("the login has ended")

// renew swaps a refresh token for an access token. It also gives the refresh token to use from now on, which is the
// same one if Cognito gave no other.
func (c cognito) renew(ctx context.Context, token string) (access, refresh string, err error) {
	source := c.oauth().TokenSource(context.WithValue(ctx, oauth2.HTTPClient, c.http), &oauth2.Token{RefreshToken: token})
	renewed, err := source.Token()
	if refused, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		if refused.ErrorCode == "invalid_grant" {
			return "", "", errLoginEnded
		}
		return "", "", refusal(refused.ErrorCode, refused.Response.StatusCode)
	}
	if err != nil {
		return "", "", errors.New(failure(ctx, "Cognito", err))
	}
	return renewed.AccessToken, renewed.RefreshToken, nil
}

// revoke ends a login at Cognito.
func (c cognito) revoke(ctx context.Context, token string) error {
	form := url.Values{"token": {token}, "client_id": {c.ClientID}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.LoginURL+"/oauth2/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("the address of the login pages can't be used")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := c.http.Do(request)
	if err != nil {
		return errors.New(failure(ctx, "Cognito", err))
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusOK {
		return nil
	}
	var answer struct{ Error string }
	_ = json.NewDecoder(io.LimitReader(response.Body, 1<<16)).Decode(&answer) // it may be anything
	return refusal(answer.Error, response.StatusCode)
}

// refusal uses only the name of the error, as the rest of the answer may repeat what was sent.
func refusal(code string, status int) error {
	if code == "" {
		return fmt.Errorf("Cognito answered %d", status)
	}
	return fmt.Errorf("Cognito answered %s", printable(code))
}

// failure says what went wrong with a request to the service of this name. It uses our own words, as the error has the
// whole address in it.
func failure(ctx context.Context, name string, err error) string {
	if errors.Is(ctx.Err(), context.Canceled) {
		return errStopped.Error()
	}
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return name + " took too long to answer"
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return name + " couldn't be reached: its address wasn't found"
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return name + " couldn't be reached safely: its certificate isn't trusted"
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return name + " couldn't be reached"
	}
	return name + "'s answer can't be read"
}
