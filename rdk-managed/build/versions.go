package main

// pinned lists the runtime's direct dependencies at the versions rdk compiled
// and tested lambdaruntime against, which are those of rdk's own go.mod. The
// build checks that this module's go.mod requires each at no lower than this,
// and the tidy-failure message tells the user to `go get` exactly these rather
// than let `go mod tidy` pick the latest.
var pinned = []pin{
	{"github.com/aws/aws-lambda-go", "v1.55.1"},
	{"github.com/aws/aws-sdk-go-v2", "v1.51.3"},
	{"github.com/aws/aws-sdk-go-v2/config", "v1.34.4"},
	{"github.com/aws/aws-sdk-go-v2/service/dynamodb", "v1.76.4"},
	{"github.com/aws/aws-sdk-go-v2/service/sqs", "v1.53.3"},
	{"github.com/aws/aws-sdk-go-v2/service/sts", "v1.57.4"},
	{"github.com/aws/smithy-go", "v1.33.0"},
	{"github.com/santhosh-tekuri/jsonschema/v6", "v6.0.3"},
	{"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-lambda-go/otellambda", "v0.73.0"},
	{"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-lambda-go/otellambda/xrayconfig", "v0.73.0"},
	{"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-sdk-go-v2/otelaws", "v0.73.0"},
	{"go.opentelemetry.io/contrib/propagators/aws", "v1.48.0"},
	{"go.opentelemetry.io/otel", "v1.48.0"},
	{"go.opentelemetry.io/otel/trace", "v1.48.0"},
	{"golang.org/x/net", "v0.64.0"},
	{"golang.org/x/text", "v0.44.0"},
}
