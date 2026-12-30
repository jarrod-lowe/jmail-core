// Package ingest answers the calls that message types make.
package ingest

import (
	"context"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

// Handler is the code behind the ingest function.
type Handler struct {
	table  string // the name of core's table
	bucket string // the name of the bucket with the files of messages
	config aws.Config
}

// New runs once per cold start. It refuses to start without the names of the table and the bucket.
func New(ctx context.Context) (*Handler, error) {
	h := &Handler{}
	for name, value := range map[string]*string{"MAIN_TABLE_NAME": &h.table, "FILES_BUCKET_NAME": &h.bucket} {
		if *value = os.Getenv(name); *value == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	var err error
	if h.config, err = config.LoadDefaultConfig(ctx); err != nil {
		return nil, err
	}
	return h, nil
}

// directory is a client for the rows that say who owns which address. A type asks about those before it knows the
// account.
func (h *Handler) directory() *dynamodb.Client { return dynamodb.NewFromConfig(h.config) }

// forAccount is the config for one account's rows and files. Everything about an account must use it. For now it is
// the function's own, which reaches every account: see rdk/ingest.yaml. This is the place to limit it.
//
// It is for rows and for adding files. What reads files uses filesOf. There are two because each will have a limit of
// its own, and AWS takes only 2,048 characters for the policy of one, which is too little for all of it.
func (h *Handler) forAccount(string) aws.Config { return h.config }

// filesOf is the config for listing and reading one account's files, and for nothing else.
func (h *Handler) filesOf(string) aws.Config { return h.config }
