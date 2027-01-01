package apitest

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
)

// Dispatcher is rdk's for one of core's functions, with this caller's limits and these routes. A test can't use the one
// that rdk generates, as that needs credentials that rdk gives only to a deployed function. So this has the same
// schemas, and Route makes the routes. The tests after a deployment use the real one.
func Dispatcher(
	t testing.TB, function string, handler httpapi.Problems, routes map[string]httpapi.Route, limit httpapi.Limiter,
) *httpapi.Dispatcher {
	t.Helper()
	d, err := httpapi.New(handler, []byte(generatedFile(t, function, "schemas.json")), routes, limit)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

var (
	bodyLimit = regexp.MustCompile(`MaxBytes: +(\d+)`)
	scope     = regexp.MustCompile(`Scope: +"([^"]+)"`)
)

// Route is the route of a call to a method, as rdk's code for the function has it. Who may make the call, and the
// biggest body that it takes, come from that code.
func Route[Request, Reply, Limits any](
	t testing.TB, function, name string, method func(context.Context, Request, Limits) (Reply, error), parameters ...httpapi.Parameter,
) httpapi.Route {
	t.Helper()
	code := generatedRoute(t, function, name)
	r := httpapi.Route{
		Name: name, Auth: httpapi.IAM, Request: "request." + strings.ToUpper(name[:1]) + name[1:], Parameters: parameters,
	}
	if of := scope.FindStringSubmatch(code); of != nil {
		r.Auth, r.Scope = httpapi.Token, of[1]
	}
	if strings.Contains(code, "httpapi.Body{") {
		r.Body = &httpapi.Body{ContentType: "application/json", MaxBytes: MaxBytes(t, function, name)}
	}
	r.Call = func(ctx context.Context, in *httpapi.Input) (httpapi.Reply, error) {
		var request Request
		if err := in.Decode(&request); err != nil {
			return httpapi.Reply{}, err
		}
		if caller, ok := reflect.ValueOf(&request).Elem().FieldByName("Caller").Addr().Interface().(*httpapi.Login); ok {
			*caller = in.Login
		}
		reply, err := method(ctx, request, in.Limits.(Limits))
		if err != nil {
			return httpapi.Reply{}, err
		}
		// Its schema has the name of its type, which ends in the status.
		returned, value := Returned(t, reply), reflect.ValueOf(reply)
		out := httpapi.Reply{Schema: "reply." + value.Type().Name(), Status: returned.Status, ContentType: returned.ContentType}
		if body := value.FieldByName("Body"); body.IsValid() {
			out.Body = body.Interface()
		}
		for field, name := range map[string]string{"CacheControl": "Cache-Control", "ETag": "ETag", "RetryAfter": "Retry-After"} {
			if header := value.FieldByName(field); header.IsValid() {
				out.Headers = append(out.Headers, httpapi.Header{Name: name, Field: field, Value: header.Interface()})
			}
		}
		return out, nil
	}
	return r
}

// MaxBytes is the biggest body that rdk takes for a call, or 0 if it sets no limit of its own or the call has no body.
func MaxBytes(t testing.TB, function, name string) int {
	t.Helper()
	most := bodyLimit.FindStringSubmatch(generatedRoute(t, function, name))
	if most == nil {
		return 0
	}
	bytes, err := strconv.Atoi(most[1])
	if err != nil {
		t.Fatal(err)
	}
	return bytes
}

// generatedRoute is what rdk's code says of a call, before how it runs it.
func generatedRoute(t testing.TB, function, name string) string {
	t.Helper()
	_, code, found := strings.Cut(generatedFile(t, function, "dispatch.go"), strconv.Quote(name)+",\n")
	if !found {
		t.Fatalf("rdk has no call %s", name)
	}
	code, _, _ = strings.Cut(code, "Call: ")
	return code
}

func generatedFile(t testing.TB, function, name string) string {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(here), "../../rdk-managed/api", function, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
