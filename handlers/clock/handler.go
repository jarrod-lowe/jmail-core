// Package clock gives each account its jobs at set times. It can read which accounts there are, and nothing that is in one.
package clock

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

// Handler is the code behind the clock function.
type Handler struct {
	table, queue string // the name of core's table, and the address of the queue of jobs
	dynamo       *dynamodb.Client
	queues       *sqs.Client
}

// New runs once per cold start. It refuses to start without the table and the queue.
func New(ctx context.Context) (*Handler, error) {
	own, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, errors.New("the function's own settings can't be read")
	}
	return with(own)
}

func with(own aws.Config) (*Handler, error) {
	h := &Handler{dynamo: dynamodb.NewFromConfig(own), queues: sqs.NewFromConfig(own)}
	for name, value := range map[string]*string{"MAIN_TABLE_NAME": &h.table, "WORK_QUEUE_URL": &h.queue} {
		if *value = os.Getenv(name); *value == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	return h, nil
}
