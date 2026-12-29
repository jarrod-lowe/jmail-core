// Package ingest answers the calls that message types make. The first call that a type makes for a message is
// about addresses and not yet about an account, so the function has credentials of its own, which can only read
// who owns which address.
package ingest

import (
	"context"
	"errors"
	"os"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

// Handler is the code behind the ingest function.
type Handler struct {
	table  string // the name of core's table
	client *dynamodb.Client
}

// New runs once per cold start. It refuses to start without the name of the table.
func New(ctx context.Context) (*Handler, error) {
	table := os.Getenv("MAIN_TABLE_NAME")
	if table == "" {
		return nil, errors.New("MAIN_TABLE_NAME is not set")
	}
	aws, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	return &Handler{table: table, client: dynamodb.NewFromConfig(aws)}, nil
}
