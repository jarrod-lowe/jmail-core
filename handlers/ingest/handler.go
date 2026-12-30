// Package ingest answers the calls that message types make.
package ingest

import (
	"context"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/listeners"
)

// Handler is the code behind the ingest function. It has no credentials: each call gets its own, with the limits in
// rdk/ingest.yaml.
type Handler struct {
	table  string // the name of core's table
	bucket string // the name of the bucket with the files of messages

	listeners func(aws.Config) commit.Listeners // those that hear of the changes of a call, with its credentials
}

// New runs once per cold start. It refuses to start without the names of the table, the bucket and the live
// updates.
func New(context.Context) (*Handler, error) {
	h := &Handler{listeners: listeners.New}
	var host, channels string // where changes are sent, which rdk's own code reads again
	for name, value := range map[string]*string{
		"MAIN_TABLE_NAME": &h.table, "FILES_BUCKET_NAME": &h.bucket, "LIVE_HOST": &host, "LIVE_CHANNELS": &channels,
	} {
		if *value = os.Getenv(name); *value == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	return h, nil
}
