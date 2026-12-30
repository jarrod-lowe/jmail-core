package api

import (
	"context"
	"fmt"
	"os"

	"github.com/jarrod-lowe/jmail-core/internal/kernel/words"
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
	core   words.Phrases // core's own, in every language
}

// New runs once per cold start: read config here. An AWS client made here has no credentials, as the
// function has none of its own: each method gets those of one account.
//
// It refuses to start without the names of the table and the bucket, so a function that answers has been given them.
func New(_ context.Context) (*Handler, error) {
	h := &Handler{}
	for name, value := range map[string]*string{"MAIN_TABLE_NAME": &h.table, "FILES_BUCKET_NAME": &h.bucket} {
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
