// Package ingest answers the calls that message types make.
package ingest

import (
	"context"
	"fmt"
	"os"
)

// Handler is the code behind the ingest function. It has no credentials: each call gets its own, with the limits in
// rdk/ingest.yaml.
type Handler struct {
	table  string // the name of core's table
	bucket string // the name of the bucket with the files of messages
}

// New runs once per cold start. It refuses to start without the names of the table and the bucket.
func New(context.Context) (*Handler, error) {
	h := &Handler{}
	for name, value := range map[string]*string{"MAIN_TABLE_NAME": &h.table, "FILES_BUCKET_NAME": &h.bucket} {
		if *value = os.Getenv(name); *value == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	return h, nil
}
