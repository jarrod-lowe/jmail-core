package ingest

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/modules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/registry"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/ingest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/ingest/limits"
)

// PutManifest answers PUT /sys/v1/types/{type}/manifest, which registers the type. If it refuses the manifest, the last
// good one stays.
func (h *Handler) PutManifest(
	ctx context.Context, request api.PutManifestRequest, caller limits.Limits,
) (api.PutManifestReply, error) {
	// The contract has rules that the API's document can't say, so its own code has the last word.
	data, err := json.Marshal(request.Body)
	if err != nil {
		return nil, errors.New("write the manifest again as JSON") // the cause could have a value in it
	}
	manifest, err := contract.ParseManifest(data)
	var broken *contract.Error
	if errors.As(err, &broken) {
		return badManifest(broken.Path), nil
	}
	if err != nil {
		return nil, err
	}
	// AWS holds the caller to the type in the path, and to nothing in the body. In a rule, a type's name has to be one that core
	// doesn't use itself.
	if manifest.Type != request.Type || modules.IsTaken(manifest.Type) {
		return badManifest("/type"), nil
	}
	config, err := caller.Manifests(ctx)
	if err != nil {
		return nil, err
	}
	err = registry.Write(ctx, dynamodb.NewFromConfig(config), h.table, manifest)
	if errors.Is(err, registry.ErrAudienceChanged) {
		return api.PutManifest409{Body: api.Error{Error: api.ErrorError{
			Kind:   api.ErrorErrorKindConflict,
			Fields: []api.ErrorField{{In: api.ErrorFieldInBody, Name: "/audience"}},
		}}}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.PutManifest204{}, nil
}

func badManifest(path string) api.PutManifest400 {
	return api.PutManifest400{Body: api.Error{Error: api.ErrorError{
		Kind:   api.ErrorErrorKindInvalidRequest,
		Fields: []api.ErrorField{{In: api.ErrorFieldInBody, Name: path}},
	}}}
}

// manifestOf reads what a type registered with, or fails with registry.ErrNotRegistered. It keeps no copy, so what a type
// registers counts from the next message.
func (h *Handler) manifestOf(ctx context.Context, kind string, caller limits.Limits) (contract.Manifest, error) {
	config, err := caller.Directory(ctx)
	if err != nil {
		return contract.Manifest{}, err
	}
	return registry.Read(ctx, dynamodb.NewFromConfig(config), h.table, kind)
}

// notRegistered is the body of the answer to a type that isn't registered. Its field tells it from other conflicts.
func notRegistered() api.Error {
	return api.Error{Error: api.ErrorError{
		Kind:   api.ErrorErrorKindConflict,
		Fields: []api.ErrorField{{In: api.ErrorFieldInPath, Name: "type"}},
	}}
}
