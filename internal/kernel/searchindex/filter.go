package searchindex

import (
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3vectors/document"
	"github.com/jarrod-lowe/jmail-core/contract"
)

// Filter is what a message has to fit to be found. With nothing in it, every message does. The index has times in whole
// seconds, so give it those.
type Filter struct {
	From     []contract.Address // it is from one of these, if there are any. AWS takes up to 100 conditions, and each counts
	Since    time.Time          // it is from then on, if this isn't zero
	Before   time.Time          // it is from before then, if this isn't zero
	Messages []string           // it is one of these, by their IDs, if there are any. Each is a condition too
}

// IsEmpty says whether every message fits.
func (f Filter) IsEmpty() bool {
	return len(f.From) == 0 && f.Since.IsZero() && f.Before.IsZero() && len(f.Messages) == 0
}

// document is the filter as AWS takes it, or nil if it is empty.
func (f Filter) document() document.Interface {
	var parts []map[string]any
	if len(f.From) > 0 {
		values := make([]string, len(f.From))
		for i, a := range f.From {
			values[i] = AddressValue(a)
		}
		parts = append(parts, map[string]any{fromField: map[string]any{"$in": values}})
	}
	times := map[string]any{}
	if !f.Since.IsZero() {
		times["$gte"] = f.Since.Unix()
	}
	if !f.Before.IsZero() {
		times["$lt"] = f.Before.Unix()
	}
	if len(times) > 0 {
		parts = append(parts, map[string]any{dateField: times})
	}
	if len(f.Messages) > 0 {
		parts = append(parts, map[string]any{messageField: map[string]any{"$in": f.Messages}})
	}
	switch len(parts) {
	case 0:
		return nil
	case 1:
		return document.NewLazyDocument(parts[0])
	}
	return document.NewLazyDocument(map[string]any{"$and": parts})
}
