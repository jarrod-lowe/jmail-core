package httpapi

import (
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/events"
)

// Auth is how API Gateway checks the caller of a call.
type Auth string

// IAM is AWS's own check of a request that is signed with a role's credentials.
const IAM Auth = "iam"

// Token is AWS's own check of a login token of the project's user pool.
const Token Auth = "token"

// Open is no check: anyone may make the call, and nothing says who does. Only the route of a call
// that the API's document opens by name has it. An empty Auth is not open, and refuses everybody.
const Open Auth = "open"

// Caller is who makes a call with the check IAM, as API Gateway's own check says. Nothing in it can be
// chosen by the caller.
type Caller struct {
	// Role is the name of the IAM role that signed the request. It is a role of the
	// account that the API is in.
	Role string
}

// CallerOf is the caller of a request to a call with the check IAM, for the code of a
// call that gets the request as it came.
func CallerOf(request events.APIGatewayV2HTTPRequest) (Caller, error) {
	return callerOf(IAM, request)
}

// callerOf also refuses a request that has no caller at all. API Gateway lets none
// through, so one that is here means that the route has lost its check.
func callerOf(auth Auth, request events.APIGatewayV2HTTPRequest) (Caller, error) {
	if auth != IAM {
		return Caller{}, errors.New("the call has no check of the caller")
	}
	a := request.RequestContext.Authorizer
	if a == nil || a.IAM == nil {
		return Caller{}, errors.New("the request has no IAM caller")
	}
	// arn:aws:sts::111122223333:assumed-role/role/session. The caller chooses the
	// session's name, so that never counts.
	arn := strings.Split(a.IAM.UserARN, ":")
	if len(arn) != 6 || arn[0] != "arn" || arn[2] != "sts" {
		return Caller{}, errors.New("the caller is not a role")
	}
	role := strings.Split(arn[5], "/")
	if len(role) != 3 || role[0] != "assumed-role" || role[1] == "" {
		return Caller{}, errors.New("the caller is not a role")
	}
	// Anyone can give a role in their own account the same name.
	if own := request.RequestContext.AccountID; own == "" || arn[4] != own {
		return Caller{}, errors.New("the caller's role is of another account")
	}
	return Caller{Role: role[1]}, nil
}

// Login is who makes a call with the check Token, as the login token says that API Gateway
// has checked. Nothing in it can be chosen by the caller.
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

// LoginOf is the caller of a request to a call with the check Token, for the code of a call
// that gets the request as it came. That the token has the call's scope was checked before.
func LoginOf(request events.APIGatewayV2HTTPRequest) (Login, error) {
	a := request.RequestContext.Authorizer
	if a == nil || a.JWT == nil {
		return Login{}, errors.New("the request has no login token")
	}
	claims := a.JWT.Claims
	// An ID token is for the app, and is no leave to do anything.
	if claims["token_use"] != "access" {
		return Login{}, errors.New("the token is not an access token")
	}
	if claims["iss"] == "" || claims["sub"] == "" {
		return Login{}, errors.New("the token does not say whose it is")
	}
	return Login{Issuer: claims["iss"], Subject: claims["sub"], Client: claims["client_id"], LoggedInAt: timeOf(claims["auth_time"])}, nil
}

// loginOf also refuses a token without the scope. API Gateway lets none through, so one that
// is here means that the route has lost its check.
func loginOf(scope string, request events.APIGatewayV2HTTPRequest) (Login, error) {
	if scope == "" {
		return Login{}, errors.New("the call has no scope")
	}
	login, err := LoginOf(request)
	if err != nil {
		return Login{}, err
	}
	if !slices.Contains(strings.Split(request.RequestContext.Authorizer.JWT.Claims["scope"], " "), scope) {
		return Login{}, errors.New("the token does not have the call's scope")
	}
	return login, nil
}

// checkOpen refuses what cannot be open: a call whose request nobody checks, and one of a function
// that has limits, as those are for a caller who is known. rdk generates neither.
func checkOpen(route Route, limit Limiter) error {
	if route.Raw != nil {
		return errors.New("a call for any path cannot be open")
	}
	if limit != nil {
		return errors.New("the call is open, and its function has limits")
	}
	return nil
}

// timeOf reads the seconds since 1970, or returns the zero time. API Gateway makes a text of
// every claim, and may write a large number with an exponent.
func timeOf(claim string) time.Time {
	const year9999 = 253402300799
	seconds, err := strconv.ParseFloat(claim, 64)
	if err != nil || math.IsNaN(seconds) || seconds < 1 || seconds > year9999 {
		return time.Time{}
	}
	return time.Unix(int64(seconds), 0).UTC()
}
