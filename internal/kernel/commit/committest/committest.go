// Package committest listens to changes in tests.
package committest

import (
	"context"
	"slices"
	"sync"
	"testing"
)

// Heard are listeners that keep what they are told.
type Heard struct {
	mu      sync.Mutex
	changes []string
}

// Changed keeps one entry for each thread of a change: the account, a slash and the thread. For a change with no thread it
// keeps one with nothing after the slash.
func (h *Heard) Changed(_ context.Context, account string, threads []string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(threads) == 0 {
		h.changes = append(h.changes, account+"/")
	}
	for _, thread := range threads {
		h.changes = append(h.changes, account+"/"+thread)
	}
	return nil
}

// Expect fails the test unless exactly these were heard since the last Expect, in this order.
func (h *Heard) Expect(t testing.TB, when string, want ...string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.Equal(h.changes, want) {
		t.Errorf("%s: the listeners heard of %q, and not of %q", when, h.changes, want)
	}
	h.changes = nil
}
