package lambdalimits

import (
	"context"
	"errors"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

// This file is for a function that handles queues. rdk emits it only to a project that has one
// with limits, as only that project then needs the client of SQS here. So no other file of the
// package may use anything of it.

// NewWait returns a function that hides one message for some seconds more, with the function's
// own credentials: the caller of a message has no say in when it is tried again. It does that and
// nothing else, so it does not give the credentials away. Call it once, after TakeCredentials.
func NewWait() (func(ctx context.Context, queueURL, receiptHandle string, seconds int32) error, error) {
	return newWait(hidden.Load())
}

func newWait(own *aws.Credentials, options ...func(*sqs.Options)) (func(ctx context.Context, queueURL, receiptHandle string, seconds int32) error, error) {
	region := os.Getenv("AWS_REGION")
	if own == nil {
		return nil, errors.New("there are no credentials: main has to call TakeCredentials first")
	}
	if region == "" {
		return nil, errors.New("AWS_REGION is not set")
	}
	client := sqs.NewFromConfig(newCache(region, *own, nil).withCredentials(*own), options...)
	return func(ctx context.Context, queueURL, receiptHandle string, seconds int32) error {
		_, err := client.ChangeMessageVisibility(ctx, &sqs.ChangeMessageVisibilityInput{QueueUrl: &queueURL, ReceiptHandle: &receiptHandle, VisibilityTimeout: seconds})
		return err
	}, nil
}
