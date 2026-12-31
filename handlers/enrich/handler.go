// Package enrich will make stored messages ready for search. So far it only logs which there are.
package enrich

import "context"

// Handler is the code behind the enrich function.
type Handler struct{}

// New runs once per cold start.
func New(context.Context) (*Handler, error) { return &Handler{}, nil }
