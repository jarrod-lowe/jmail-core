// Package maylisten decides who may listen to the live updates. rdk has checked the token, its scope and the form of the
// channel before it asks.
package maylisten

import "context"

// Handler is the code behind the may-listen function. It keeps nothing.
type Handler struct{}

// New runs once per cold start.
func New(context.Context) (*Handler, error) { return &Handler{}, nil }
