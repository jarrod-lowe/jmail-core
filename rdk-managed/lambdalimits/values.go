package lambdalimits

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/aws/aws-lambda-go/events"
)

// Value is a named value of the caller. JWTClaim, IAMRole, InputField and PathVariable make one.
type Value struct {
	name   string
	source source
}

// source is where a value comes from. A source of another kind is a new type here with a
// function that makes a Value of it. The ids in a caller's own rows of a DynamoDB table are
// not one: a caller has several, and the handler chooses. They are in rows.go, which is there
// only if the project uses it.
type source interface {
	// check says why the source cannot work with an input of the type.
	check(in reflect.Type) error
	// read returns the value. It returns ErrRefused if the caller has none, and a
	// noVariableError if the call is one that does not have it.
	read(ctx context.Context, in any) (string, error)
}

// JWTClaim is a claim of the token that the API's JWT authorizer has checked. The input has
// to be an events.APIGatewayV2HTTPRequest, or a TokenHolder. Use a claim that the caller cannot
// change, such as sub.
func JWTClaim(name, claim string) Value { return Value{name, jwtClaim(claim)} }

// IAMRole is the name of the role that signed the request, as the API's IAM authorizer says.
// The input has to be an events.APIGatewayV2HTTPRequest. The name of the session does not
// count, as the caller chooses it. A caller that is not a role of the API's own account is
// refused.
func IAMRole(name string) Value { return Value{name, iamRole{}} }

// InputField is a text field at the top level of the input, by its name in JSON. The input
// can be any struct but an HTTP event, where only an authorizer can say who the caller is.
// The value is that of the field in Go, so it is what the handler sees, too.
func InputField(name, field string) Value { return Value{name, inputField(field)} }

// PathVariable is a variable of the path that the API matched, such as acct for {acct}. The input
// has to be an events.APIGatewayV2HTTPRequest. The caller chooses it, so it says what the call is
// about, and not who makes it: use it only where each caller may name any value. So a caller that
// is not a role is refused, and one with a login token too.
func PathVariable(name, variable string) Value { return Value{name, pathVariable(variable)} }

var httpRequest = reflect.TypeFor[events.APIGatewayV2HTTPRequest]()

func checkHTTP(in reflect.Type) error {
	if in != httpRequest {
		return fmt.Errorf("the input has to be an %s, and is %s", httpRequest, in)
	}
	return nil
}

// authorizer returns what the API's authorizer says of the caller. It can be nil.
func authorizer(in any) *events.APIGatewayV2HTTPRequestContextAuthorizerDescription {
	request, _ := in.(events.APIGatewayV2HTTPRequest)
	return request.RequestContext.Authorizer
}

// TokenHolder is an input of rdk's own that comes with a login token, whose signature and
// expiry AWS has checked: a request to listen to live updates. TokenClaim is "" for a claim that
// the token does not have.
type TokenHolder interface{ TokenClaim(name string) string }

type jwtClaim string

func (c jwtClaim) check(in reflect.Type) error {
	if c == "" {
		return errors.New("the claim has no name")
	}
	if in.Implements(reflect.TypeFor[TokenHolder]()) {
		return nil
	}
	return checkHTTP(in)
}

func (c jwtClaim) read(_ context.Context, in any) (string, error) {
	if holder, ok := in.(TokenHolder); ok {
		return holder.TokenClaim(string(c)), nil // an empty value is refused later
	}
	a := authorizer(in)
	if a == nil || a.JWT == nil {
		return "", refused("the request has no JWT")
	}
	return a.JWT.Claims[string(c)], nil // an empty value is refused later
}

type iamRole struct{}

func (iamRole) check(in reflect.Type) error { return checkHTTP(in) }

func (iamRole) read(_ context.Context, in any) (string, error) {
	a := authorizer(in)
	if a == nil || a.IAM == nil {
		return "", refused("the request has no IAM caller")
	}
	// arn:aws:sts::111122223333:assumed-role/role/session
	arn := strings.Split(a.IAM.UserARN, ":")
	if len(arn) != 6 || arn[0] != "arn" || arn[2] != "sts" {
		return "", refused("the caller is not a role")
	}
	role := strings.Split(arn[5], "/")
	if len(role) != 3 || role[0] != "assumed-role" {
		return "", refused("the caller is not a role")
	}
	// Anyone can give a role in their own account the same name.
	if own := in.(events.APIGatewayV2HTTPRequest).RequestContext.AccountID; own == "" || arn[4] != own {
		return "", refused("the caller's role is of another account")
	}
	return role[1], nil
}

type pathVariable string

// noVariableError says that the call's path has no such variable.
type noVariableError struct{ route, variable string }

func (e *noVariableError) Error() string {
	return fmt.Sprintf("the path of the call %q has no {%s}, so this limit cannot be used for it", e.route, e.variable)
}

func (v pathVariable) check(in reflect.Type) error {
	if v == "" {
		return errors.New("the variable of the path has no name")
	}
	return checkHTTP(in)
}

func (v pathVariable) read(ctx context.Context, in any) (string, error) {
	if _, err := (iamRole{}).read(ctx, in); err != nil {
		return "", err
	}
	request := in.(events.APIGatewayV2HTTPRequest) // as iamRole has read it
	if request.RequestContext.Authorizer.JWT != nil {
		return "", refused("the request has a JWT")
	}
	// By the route, as {name+} has the same key among the parameters, and can hold any path.
	if _, path, _ := strings.Cut(request.RouteKey, " "); !slices.Contains(strings.Split(path, "/"), "{"+string(v)+"}") {
		return "", &noVariableError{request.RouteKey, string(v)}
	}
	return request.PathParameters[string(v)], nil // an empty value is refused later
}

type inputField string

func (f inputField) check(in reflect.Type) error {
	_, err := f.index(in)
	return err
}

// index finds the field.
func (f inputField) index(in reflect.Type) (int, error) {
	if in.Kind() == reflect.Pointer {
		in = in.Elem()
	}
	if in.Kind() != reflect.Struct {
		return 0, fmt.Errorf("the input has to be a struct, and is %s", in)
	}
	// By its fields, as a user can write a type of their own for such an event.
	for _, field := range reflect.VisibleFields(in) {
		switch strings.ToLower(jsonName(field)) {
		case "requestcontext", "headers", "multivalueheaders", "rawpath":
			return 0, fmt.Errorf("the input %s looks like an HTTP event, whose fields the caller chooses", in)
		}
	}
	found := -1
	for i := range in.NumField() {
		if name := jsonName(in.Field(i)); name == "" || name != string(f) {
			continue
		}
		if found >= 0 {
			return 0, fmt.Errorf("the input %s has two fields %q", in, string(f))
		}
		found = i
	}
	if found < 0 {
		return 0, fmt.Errorf("the input %s has no field %q at the top level of its JSON", in, string(f))
	}
	if t := in.Field(found).Type; t.Kind() != reflect.String {
		return 0, fmt.Errorf("the field %q of the input %s has to be a text, and is %s", string(f), in, t)
	}
	return found, nil
}

// jsonName is the name of a field in JSON, or "" if it is not there.
func jsonName(field reflect.StructField) string {
	tag := field.Tag.Get("json")
	if !field.IsExported() || tag == "-" {
		return ""
	}
	if name, _, _ := strings.Cut(tag, ","); name != "" {
		return name
	}
	return field.Name
}

func (f inputField) read(_ context.Context, in any) (string, error) {
	v := reflect.ValueOf(in)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return "", refused("there is no input")
		}
		v = v.Elem()
	}
	i, err := f.index(v.Type())
	if err != nil {
		return "", err
	}
	return v.Field(i).String(), nil
}
