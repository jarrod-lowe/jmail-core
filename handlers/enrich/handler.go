// Package enrich makes stored messages ready for search: it gets the vectors of what they say, and stores those in the index
// of their account.
package enrich

import (
	"context"
	"fmt"
	"os"
)

// Handler is the code behind the enrich function.
type Handler struct {
	table   string // the name of core's table
	bucket  string // the name of the bucket with the files of messages
	indexes string // the name of the bucket with the search indexes
	model   string // the ARN of the profile for the model that makes vectors
	region  string // where to ask that model
}

// New runs once per cold start. It refuses to start without all of its names. An AWS client made here has no credentials, as
// the function has none of its own: each message gets those of its account.
func New(context.Context) (*Handler, error) {
	h := &Handler{}
	for name, value := range map[string]*string{
		"MAIN_TABLE_NAME": &h.table, "FILES_BUCKET_NAME": &h.bucket, "SEARCH_VECTOR_BUCKET_NAME": &h.indexes,
		"EMBED_PROFILE_ARN": &h.model, "EMBED_REGION": &h.region,
	} {
		if *value = os.Getenv(name); *value == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	return h, nil
}
