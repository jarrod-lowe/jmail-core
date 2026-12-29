package api

import (
	"context"
	"errors"
	"os"
)

// Handler is the code behind the api function, with a method for each of its calls.
// The methods are in the other files here. rdk created this file once; from now on it is
// yours, and rdk will not touch it again.
//
// Log with the context that a method gets, as in slog.InfoContext(ctx, ...), so lines carry
// the request and trace ids. Methods may be called concurrently if the function is
// configured for concurrency.
type Handler struct {
	table string // the name of core's table
}

// New runs once per cold start: read config here. An AWS client made here has no credentials, as the
// function has none of its own: each method gets those of one account.
//
// It refuses to start without the name of the table, so a function that answers has been given one.
func New(_ context.Context) (*Handler, error) {
	table := os.Getenv("MAIN_TABLE_NAME")
	if table == "" {
		return nil, errors.New("MAIN_TABLE_NAME is not set")
	}
	return &Handler{table: table}, nil
}
