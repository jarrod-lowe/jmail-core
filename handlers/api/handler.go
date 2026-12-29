package api

import "context"

// Handler is the code behind the api function, with a method for each of its calls.
// The methods are in the other files here. rdk created this file once; from now on it is
// yours, and rdk will not touch it again.
//
// Log with the context that a method gets, as in slog.InfoContext(ctx, ...), so lines carry
// the request and trace ids. Methods may be called concurrently if the function is
// configured for concurrency.
type Handler struct{}

// New runs once per cold start: create SDK clients and read config here.
func New(ctx context.Context) (*Handler, error) { return &Handler{}, nil }
