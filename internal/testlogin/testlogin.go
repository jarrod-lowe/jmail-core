// Package testlogin logs in to core's API as the test login tester, for the commands that a person runs in the test
// environment. The tests after a deployment have code of rdk's own for this.
//
// The login's secret is known to nobody. So this gives it a second one, gets a token with that, and deletes it again,
// with the AWS login of whoever runs the command. No error here has the secret or the token in it.
package testlogin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/smithy-go"
)

const (
	// Env is the only environment that this is for.
	Env = "test"

	// These are where rdk/addresses.yaml publishes them.
	issuerName = "/published/" + Env + "/jmail-core/login/issuer"
	loginName  = "/published/" + Env + "/jmail-core/login/login-url"

	app = "rdk-test-login-tester" // rdk's name for the login tester of rdk/people.yaml
)

const (
	// Cognito remembers an app for about two minutes after a login, so it may take that long to know a new secret.
	secretLimit = 4 * time.Minute
	pause       = 5 * time.Second
	// staleAfter is longer than any run keeps its secret, a run of the tests after a deployment too.
	staleAfter    = 10 * time.Minute
	deletionLimit = 40 * time.Second
	requestLimit  = 15 * time.Second
)

// Login gets tokens. Rest is how it waits.
type Login struct {
	AWS  aws.Config
	HTTP http.RoundTripper // the usual one if nil
	Rest func(ctx context.Context, d time.Duration) error
}

// New is a Login with this AWS config.
func New(cfg aws.Config) Login { return Login{AWS: cfg, Rest: rest} }

func rest(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// Token gets a token, which works for 15 minutes. If ctx ends meanwhile, the secret is deleted first.
func (l Login) Token(ctx context.Context) (token string, err error) {
	pool, address, err := l.find(ctx)
	if err != nil {
		return "", err
	}
	client := cognitoidentityprovider.NewFromConfig(l.AWS)
	id, err := findApp(ctx, client, pool)
	if err != nil {
		return "", err
	}
	// If this were cut off, there could be a secret that nobody deletes.
	made, err := addSecret(context.WithoutCancel(ctx), client, pool, id)
	if err != nil {
		return "", err
	}
	defer func() {
		if left := l.deleteSecret(context.WithoutCancel(ctx), client, pool, id, made.ClientSecretId); left != nil {
			token, err = "", errors.Join(err, left)
		}
	}()
	return l.ask(ctx, address, id, aws.ToString(made.ClientSecretValue))
}

var poolID = regexp.MustCompile(`^[a-z0-9-]+_[A-Za-z0-9]+$`)

// find reads which user pool it is, and the address of its login pages.
func (l Login) find(ctx context.Context) (pool, address string, err error) {
	answer, err := ssm.NewFromConfig(l.AWS).GetParameters(ctx, &ssm.GetParametersInput{Names: []string{issuerName, loginName}})
	if err != nil {
		return "", "", err
	}
	for _, p := range answer.Parameters {
		switch value := aws.ToString(p.Value); aws.ToString(p.Name) {
		case issuerName: // https://<host>/<pool>
			pool = value[strings.LastIndex(value, "/")+1:]
		case loginName:
			address = value
		}
	}
	if !poolID.MatchString(pool) {
		return "", "", errors.New("AWS doesn't say which user pool core has: " + issuerName + " is missing or wrong")
	}
	// The secret is sent there.
	if u, err := url.Parse(address); err != nil || u.Hostname() == "" || address != "https://"+u.Host {
		return "", "", errors.New("AWS doesn't say where to log in: " + loginName + " is missing or wrong")
	}
	return pool, address, nil
}

func findApp(ctx context.Context, client *cognitoidentityprovider.Client, pool string) (id string, err error) {
	pages := cognitoidentityprovider.NewListUserPoolClientsPaginator(client,
		&cognitoidentityprovider.ListUserPoolClientsInput{UserPoolId: &pool, MaxResults: aws.Int32(60)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return "", err
		}
		for _, c := range page.UserPoolClients {
			if aws.ToString(c.ClientName) == app {
				return aws.ToString(c.ClientId), nil
			}
		}
	}
	return "", errors.New("the user pool has no test login tester")
}

// addSecret adds a secret. An app can have two, and one is the login's own. So if there are two, another run has one, or
// left it behind when it was killed.
func addSecret(
	ctx context.Context, client *cognitoidentityprovider.Client, pool, id string,
) (*types.ClientSecretDescriptorType, error) {
	add := func() (*types.ClientSecretDescriptorType, error) {
		limited, cancel := context.WithTimeout(ctx, requestLimit)
		defer cancel()
		made, err := client.AddUserPoolClientSecret(limited, &cognitoidentityprovider.AddUserPoolClientSecretInput{UserPoolId: &pool, ClientId: &id})
		if err != nil {
			return nil, err
		}
		return made.ClientSecretDescriptor, nil
	}
	made, err := add()
	if _, full := errors.AsType[*types.LimitExceededException](err); !full {
		return made, err
	}
	limited, cancel := context.WithTimeout(ctx, requestLimit)
	defer cancel()
	list, err := client.ListUserPoolClientSecrets(limited, &cognitoidentityprovider.ListUserPoolClientSecretsInput{UserPoolId: &pool, ClientId: &id})
	if err != nil {
		return nil, err
	}
	var newest types.ClientSecretDescriptorType
	for _, s := range list.ClientSecrets {
		if newest.ClientSecretId == nil || aws.ToTime(s.ClientSecretCreateDate).After(aws.ToTime(newest.ClientSecretCreateDate)) {
			newest = s
		}
	}
	if len(list.ClientSecrets) < 2 || time.Since(aws.ToTime(newest.ClientSecretCreateDate)) < staleAfter {
		return nil, errors.New("another run is logging in, or was killed while it did: try again in 10 minutes")
	}
	if err := remove(limited, client, pool, id, newest.ClientSecretId); err != nil {
		return nil, err
	}
	return add()
}

func remove(ctx context.Context, client *cognitoidentityprovider.Client, pool, id string, secret *string) error {
	_, err := client.DeleteUserPoolClientSecret(ctx,
		&cognitoidentityprovider.DeleteUserPoolClientSecretInput{UserPoolId: &pool, ClientId: &id, ClientSecretId: secret})
	return err
}

// deleteSecret tries for a while, as a secret that is left works for whoever has it.
func (l Login) deleteSecret(ctx context.Context, client *cognitoidentityprovider.Client, pool, id string, secret *string) error {
	ctx, cancel := context.WithTimeout(ctx, deletionLimit)
	defer cancel()
	for {
		err := remove(ctx, client, pool, id, secret)
		if _, gone := errors.AsType[*types.ResourceNotFoundException](err); err == nil || gone {
			return nil
		}
		if l.Rest(ctx, pause) != nil {
			return fmt.Errorf("the temporary secret of the test login couldn't be deleted%s. Run this again in 10 minutes, which deletes it", because(err))
		}
	}
}

// because is only the name of an error of AWS's, as its text can have the account and the role.
func because(err error) string {
	if e, ok := errors.AsType[smithy.APIError](err); ok {
		return " (" + e.ErrorCode() + ")"
	}
	return ""
}

// ask exchanges the secret for a token, and tries again until Cognito knows the secret.
func (l Login) ask(ctx context.Context, address, id, secret string) (string, error) {
	client := &http.Client{
		Transport: l.HTTP,
		Timeout:   requestLimit,
		// What it sends is secret, so it goes nowhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for left := secretLimit; ; left -= pause {
		token, err := askOnce(ctx, client, address, id, secret)
		if err == nil {
			return token, nil
		}
		if ctx.Err() != nil {
			return "", errors.New("the login was stopped")
		}
		if left <= 0 {
			return "", err
		}
		if l.Rest(ctx, pause) != nil {
			return "", errors.New("the login was stopped")
		}
	}
}

var (
	aToken = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)
	aWord  = regexp.MustCompile(`^[a-z_]{1,60}$`)
)

func askOnce(ctx context.Context, client *http.Client, address, id, secret string) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address+"/oauth2/token",
		strings.NewReader(url.Values{"grant_type": {"client_credentials"}}.Encode()))
	if err != nil {
		return "", errors.New("the address of the login pages can't be used")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.SetBasicAuth(id, secret)
	answer, err := client.Do(request)
	if err != nil {
		return "", errors.New("the login pages don't answer")
	}
	defer func() { _ = answer.Body.Close() }()
	var got struct {
		Token string `json:"access_token"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(answer.Body, 1<<16)).Decode(&got) // it may be anything
	switch {
	case answer.StatusCode != http.StatusOK && aWord.MatchString(got.Error):
		return "", fmt.Errorf("Cognito gives no token: %d %s", answer.StatusCode, got.Error)
	case answer.StatusCode != http.StatusOK:
		return "", fmt.Errorf("Cognito gives no token: %d", answer.StatusCode)
	case !aToken.MatchString(got.Token):
		return "", errors.New("Cognito's answer has no token")
	}
	return got.Token, nil
}
