package httpapi

import (
	"errors"
	"strings"

	"github.com/aws/aws-lambda-go/events"
)

// Auth is how API Gateway checks the caller of a call.
type Auth string

// IAM is AWS's own check of a request that is signed with a role's credentials.
const IAM Auth = "iam"

// Caller is who makes a call, as API Gateway's own check says. Nothing in it can be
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
