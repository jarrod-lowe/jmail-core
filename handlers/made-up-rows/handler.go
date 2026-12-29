// Package madeuprows writes the made-up accounts that the tests after a deployment use. It is apart from
// the function api, so that api can't change who is a member of what.
package madeuprows

import (
	"context"
	"errors"
	"os"
)

// Handler is the code behind the made-up-rows function.
type Handler struct {
	table string // the name of core's table
}

// New runs once per cold start.
func New(_ context.Context) (*Handler, error) {
	table := os.Getenv("MAIN_TABLE_NAME")
	if table == "" {
		return nil, errors.New("MAIN_TABLE_NAME is not set")
	}
	return &Handler{table: table}, nil
}
