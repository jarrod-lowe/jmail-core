package api

import (
	"context"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/words"
	"github.com/jarrod-lowe/jmail-core/internal/listeners"
)

// Handler is the code behind the api function, with a method for each of its calls.
// The methods are in the other files here. rdk created this file once; from now on it is
// yours, and rdk will not touch it again.
//
// Log with the context that a method gets, as in slog.InfoContext(ctx, ...), so lines carry
// the request and trace ids. Methods may be called concurrently if the function is
// configured for concurrency.
type Handler struct {
	table  string        // the name of core's table
	bucket string        // the name of the bucket with the files of messages
	search string        // the name of the bucket with the search indexes
	model  string        // the ARN of the profile for the model that makes vectors
	region string        // where to ask that model
	rerank string        // the ARN of the profile for the model that puts what a search found in order
	oregon string        // where to ask that one, which is another Region
	core   words.Phrases // core's own, in every language

	channels  string                            // how the name of each channel of live updates starts
	listeners func(aws.Config) commit.Listeners // those that hear of the changes of a call, with its credentials
}

// New runs once per cold start: read config here. An AWS client made here has no credentials, as the
// function has none of its own: each method gets those of one account.
//
// It refuses to start without the names of the table, the buckets, the models and the live updates, so a function that answers
// has been given them.
func New(_ context.Context) (*Handler, error) {
	h := &Handler{listeners: listeners.New}
	var host string // where changes are sent, which rdk's own code reads again
	for name, value := range map[string]*string{
		"MAIN_TABLE_NAME": &h.table, "FILES_BUCKET_NAME": &h.bucket, "SEARCH_VECTOR_BUCKET_NAME": &h.search,
		"EMBED_PROFILE_ARN": &h.model, "EMBED_REGION": &h.region,
		"RERANK_PROFILE_ARN": &h.rerank, "RERANK_REGION": &h.oregon,
		"LIVE_CHANNELS": &h.channels, "LIVE_HOST": &host,
	} {
		if *value = os.Getenv(name); *value == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	var err error
	if h.core, err = words.Core(); err != nil {
		return nil, fmt.Errorf("core's own words: %w", err)
	}
	return h, nil
}
