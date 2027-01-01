// Package enrich will make stored messages ready for search. So far it makes the index of their account, and logs which
// there are.
package enrich

import (
	"context"
	"fmt"
	"os"
)

// Handler is the code behind the enrich function.
type Handler struct {
	table  string // the name of core's table
	bucket string // the name of the bucket with the search indexes
}

// New runs once per cold start. It refuses to start without the names of the table and the bucket. An AWS client made here
// has no credentials, as the function has none of its own: each message gets those of its account.
func New(context.Context) (*Handler, error) {
	h := &Handler{}
	for name, value := range map[string]*string{"MAIN_TABLE_NAME": &h.table, "SEARCH_VECTOR_BUCKET_NAME": &h.bucket} {
		if *value = os.Getenv(name); *value == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	return h, nil
}
