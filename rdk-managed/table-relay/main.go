// Command table-relay sends the events that a definition of a DynamoDB table describes to an event
// bus. rdk writes it, the same in every project, and settings.json beside it says which events. It is
// a real package in rdk's own module, where it is tested. Edits made here are lost.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/eventbridgev2"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"rdk.invalid/table-relay/sending"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	relay, err := start(os.Getenv, log)
	if err != nil {
		log.Error("the relay can't start", "problem", err.Error())
		os.Exit(1)
	}
	lambda.Start(relay.Handle)
}

// start makes the relay from what Terraform and the zip give it.
func start(env func(string) string, log *slog.Logger) (*sending.Relay, error) {
	r := &sending.Relay{Log: log, Now: time.Now, Places: sending.Places{Waiting: env("WAITING_QUEUE"), Unsent: env("UNSENT_QUEUE")}}
	raw, err := os.ReadFile(filepath.Join(env("LAMBDA_TASK_ROOT"), "settings.json"))
	if err != nil {
		return nil, err
	}
	for _, from := range []struct {
		what string
		raw  []byte
		to   any
	}{
		{"settings.json", raw, &r.Settings},
		{"BUSES", []byte(env("BUSES")), &r.Places.Buses},
		{"KEEP_TRYING", []byte(env("KEEP_TRYING")), &r.Places.KeepTrying},
	} {
		if err := json.Unmarshal(from.raw, from.to); err != nil {
			return nil, fmt.Errorf("%s: %w", from.what, err)
		}
	}
	if r.Places.Waiting == "" || r.Places.Unsent == "" {
		return nil, fmt.Errorf("WAITING_QUEUE or UNSENT_QUEUE is not set")
	}
	// Only what this needs of the SDK's configuration, so that the function starts fast: Lambda gives
	// the Region and the credentials in variables.
	cfg := aws.Config{
		Region: env("AWS_REGION"),
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: env("AWS_ACCESS_KEY_ID"), SecretAccessKey: env("AWS_SECRET_ACCESS_KEY"), SessionToken: env("AWS_SESSION_TOKEN")}, nil
		}),
		HTTPClient: awshttp.NewBuildableClient().WithTimeout(10 * time.Second),
		Retryer: func() aws.Retryer {
			return retry.NewStandard(func(o *retry.StandardOptions) { o.MaxBackoff = 2 * time.Second })
		},
	}
	r.Bus, r.Queues = eventbridgev2.NewFromConfig(cfg), sqs.NewFromConfig(cfg)
	return r, nil
}
