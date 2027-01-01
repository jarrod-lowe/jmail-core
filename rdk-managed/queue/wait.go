package queue

import (
	"context"
	"errors"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

// OwnWait is the Wait of a function without limits: it uses the function's own credentials,
// which are in its environment.
func OwnWait() Wait { return ownWait() }

func ownWait(options ...func(*sqs.Options)) Wait {
	client := sqs.New(sqs.Options{Region: os.Getenv("AWS_REGION"), Credentials: aws.CredentialsProviderFunc(fromEnvironment)}, options...)
	return func(ctx context.Context, queueURL, receiptHandle string, seconds int32) error {
		_, err := client.ChangeMessageVisibility(ctx, &sqs.ChangeMessageVisibilityInput{QueueUrl: &queueURL, ReceiptHandle: &receiptHandle, VisibilityTimeout: seconds})
		return err
	}
}

// fromEnvironment is where Lambda puts them. The SDK's package config looks in more places, and
// brings more modules with it.
func fromEnvironment(context.Context) (aws.Credentials, error) {
	c := aws.Credentials{AccessKeyID: os.Getenv("AWS_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("AWS_SECRET_ACCESS_KEY"), SessionToken: os.Getenv("AWS_SESSION_TOKEN"), Source: "environment"}
	if !c.HasKeys() {
		return c, errors.New("there are no credentials in the environment")
	}
	return c, nil
}
