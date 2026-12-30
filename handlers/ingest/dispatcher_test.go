package ingest

import (
	"context"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/apitest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/httpapi"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/ingest/limits"
)

// dispatcher has the routes written out again from rdk-managed/api/ingest/dispatch.go.
func dispatcher(t *testing.T, caller limits.Limits) *httpapi.Dispatcher {
	t.Helper()
	h := &Handler{table: "main", bucket: "files", listeners: func(aws.Config) commit.Listeners { return commit.Nobody }}
	if l, ok := caller.(*limited); ok && l.heard != nil {
		h.listeners = func(aws.Config) commit.Listeners { return l.heard }
	}
	kind := httpapi.Parameter{Name: "type", In: "path", Field: "Type"}
	account := httpapi.Parameter{Name: "acct", In: "path", Field: "Acct"}
	return apitest.Dispatcher(t, "ingest", h, map[string]httpapi.Route{
		resolve:     apitest.Route(t, "ingest", "resolveAddresses", h.ResolveAddresses, kind),
		putManifest: apitest.Route(t, "ingest", "putManifest", h.PutManifest, kind),
		prepare:     apitest.Route(t, "ingest", "prepareMessage", h.PrepareMessage, kind, account),
		postCommit:  apitest.Route(t, "ingest", "commitMessage", h.CommitMessage, kind, account),
		checkLimits: apitest.Route(t, "ingest", "checkAccountLimits", h.CheckAccountLimits, account),
	}, func(context.Context, events.APIGatewayV2HTTPRequest) (any, error) { return caller, nil })
}
