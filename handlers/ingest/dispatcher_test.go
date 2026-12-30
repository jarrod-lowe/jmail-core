package ingest

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/ingest/limits"
)

// dispatcher is rdk's, with this caller's limits. A test can't use the one that calls.New makes, as that needs
// credentials that rdk gives only to a deployed function. So this has the same schemas, and the routes written out again
// from rdk-managed/api/ingest/dispatch.go. The tests after a deployment use the real one.
func dispatcher(t *testing.T, caller limits.Limits) *httpapi.Dispatcher {
	t.Helper()
	schemas, err := os.ReadFile("../../rdk-managed/api/ingest/schemas.json")
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{table: "main", bucket: "files"}
	kind := httpapi.Parameter{Name: "type", In: "path", Field: "Type"}
	account := httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}
	d, err := httpapi.New(h, schemas, map[string]httpapi.Route{
		resolve:     route(t, "resolveAddresses", h.ResolveAddresses, kind),
		prepare:     route(t, "prepareMessage", h.PrepareMessage, kind, account),
		commit:      route(t, "commitMessage", h.CommitMessage, kind, account),
		checkLimits: route(t, "checkAccountLimits", h.CheckAccountLimits, account),
		otherType: {Name: "otherTypeCall", Auth: httpapi.IAM, Raw: func(
			ctx context.Context, in *httpapi.Input,
		) (events.APIGatewayV2HTTPResponse, error) {
			return h.OtherTypeCall(ctx, in.Event, in.Limits.(limits.Limits))
		}},
	}, func(context.Context, events.APIGatewayV2HTTPRequest) (any, error) { return caller, nil })
	if err != nil {
		t.Fatal(err)
	}
	return d
}

const otherType = "ANY /sys/v1/types/{type}/{path+}"

func route[Request, Reply any](
	t *testing.T, name string, method func(context.Context, Request, limits.Limits) (Reply, error), parameters ...httpapi.Parameter,
) httpapi.Route {
	t.Helper()
	title := strings.ToUpper(name[:1]) + name[1:]
	r := httpapi.Route{Name: name, Auth: httpapi.IAM, Request: "request." + title, Parameters: parameters}
	if most := maxBytes(t, name); most > 0 {
		r.Body = &httpapi.Body{ContentType: "application/json", MaxBytes: most}
	}
	r.Call = func(ctx context.Context, in *httpapi.Input) (httpapi.Reply, error) {
		var request Request
		if err := in.Decode(&request); err != nil {
			return httpapi.Reply{}, err
		}
		reply, err := method(ctx, request, in.Limits.(limits.Limits))
		if err != nil {
			return httpapi.Reply{}, err
		}
		return generated(t, reply), nil
	}
	return r
}

// generated is what rdk makes of a reply: its schema has the name of its type, which ends in the status.
func generated(t *testing.T, reply any) httpapi.Reply {
	t.Helper()
	returned, value := apitest.Returned(t, reply), reflect.ValueOf(reply)
	return httpapi.Reply{
		Schema: "reply." + value.Type().Name(), Status: returned.Status,
		ContentType: returned.ContentType, Body: value.FieldByName("Body").Interface(),
	}
}

// maxBytes is the biggest body that rdk takes for a call, or 0 if the call has none.
func maxBytes(t *testing.T, operation string) int {
	t.Helper()
	raw, err := os.ReadFile("../../rdk-managed/api/ingest/dispatch.go")
	if err != nil {
		t.Fatal(err)
	}
	_, call, found := strings.Cut(string(raw), fmt.Sprintf("Name: %q", operation))
	if !found {
		t.Fatalf("rdk has no call %s", operation)
	}
	call, _, _ = strings.Cut(call, "Call: ")
	_, limit, found := strings.Cut(call, "MaxBytes: ")
	if !found {
		return 0
	}
	var most int
	if _, err := fmt.Sscanf(limit, "%d", &most); err != nil {
		t.Fatal(err)
	}
	return most
}
