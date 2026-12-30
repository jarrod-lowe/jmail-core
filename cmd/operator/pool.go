package main

import (
	"context"
	"crypto/rand"
	"errors"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/jarrod-lowe/jmail-core/internal/users"
)

// anIssuer ends with the ID of the user pool.
var anIssuer = regexp.MustCompile(`^https://[a-z0-9.-]+/([a-z0-9-]+_[A-Za-z0-9]+)$`)

// What find can look for.
const (
	byEmail = string(types.UsernameAttributeTypeEmail)
	bySub   = "sub"
)

var (
	errSeveral = errors.New("more than one login has that address, so this can't tell which is meant")
	errNoSub   = errors.New("AWS doesn't give that login's sub")
)

// pool is the user pool of an environment.
type pool struct {
	client *cognitoidentityprovider.Client
	id     string
	issuer string // exactly as tokens have it
}

// inPool is somebody who can log in.
type inPool struct {
	name    string // the pool's own name for them
	login   users.Login
	enabled bool
}

func poolOf(ctx context.Context, cfg aws.Config, env string) (pool, error) {
	parameter := "/published/" + env + "/jmail-core/login/issuer" // where rdk/addresses.yaml publishes it
	published, err := ssm.NewFromConfig(cfg).GetParameter(ctx, &ssm.GetParameterInput{Name: &parameter})
	if err != nil {
		return pool{}, err
	}
	issuer := aws.ToString(published.Parameter.Value)
	parts := anIssuer.FindStringSubmatch(issuer)
	if parts == nil {
		return pool{}, errors.New("AWS doesn't say which user pool core has: " + parameter + " is wrong")
	}
	return pool{cognitoidentityprovider.NewFromConfig(cfg), parts[1], issuer}, nil
}

// find gives everybody whose attribute is exactly this value, which must have no quote or backslash.
func (p pool) find(ctx context.Context, attribute, value string) ([]inPool, error) {
	var found []inPool
	pages := cognitoidentityprovider.NewListUsersPaginator(p.client, &cognitoidentityprovider.ListUsersInput{
		UserPoolId: &p.id, Filter: aws.String(attribute + ` = "` + value + `"`), AttributesToGet: []string{bySub},
	})
	for pages.HasMorePages() { // a page can be empty when there are more
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, user := range page.Users {
			login, err := p.loginOf(user)
			if err != nil {
				return nil, err
			}
			found = append(found, inPool{aws.ToString(user.Username), login, user.Enabled})
		}
	}
	return found, nil
}

func (p pool) loginOf(user types.UserType) (users.Login, error) {
	for _, attribute := range user.Attributes {
		if sub := aws.ToString(attribute.Value); aws.ToString(attribute.Name) == bySub && sub != "" {
			return users.Login{Issuer: p.issuer, Subject: sub}, nil
		}
	}
	return users.Login{}, errNoSub
}

// remove deletes a login, with its passkeys, if it is still there.
func (p pool) remove(ctx context.Context, name string) error {
	_, err := p.client.AdminDeleteUser(ctx, &cognitoidentityprovider.AdminDeleteUserInput{UserPoolId: &p.id, Username: &name})
	if _, gone := errors.AsType[*types.UserNotFoundException](err); gone {
		return nil
	}
	return err
}

// add makes a login with this address, and gives the password for its first use. Nothing is sent to the address, as its
// mail may go to the account that nobody can open.
func (p pool) add(ctx context.Context, email string) (l users.Login, password string, err error) {
	password = rand.Text() // the pool wants 12 characters or more, of any kind
	made, err := p.client.AdminCreateUser(ctx, &cognitoidentityprovider.AdminCreateUserInput{
		UserPoolId: &p.id, Username: &email, TemporaryPassword: &password, MessageAction: types.MessageActionTypeSuppress,
		UserAttributes: []types.AttributeType{
			{Name: aws.String(byEmail), Value: &email},
			{Name: aws.String("email_verified"), Value: aws.String("true")},
		},
	})
	if _, exists := errors.AsType[*types.UsernameExistsException](err); exists {
		return users.Login{}, "", errors.New(
			"a login has that address already: if you wrote it as when it was made, with the same capitals, wait a minute first")
	}
	if err != nil {
		return users.Login{}, "", err
	}
	if made.User == nil {
		return users.Login{}, "", errNoSub
	}
	l, err = p.loginOf(*made.User)
	return l, password, err
}
