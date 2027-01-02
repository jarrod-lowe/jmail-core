package api

import "testing"

func TestNewNeedsItsNames(t *testing.T) {
	names := []string{
		"MAIN_TABLE_NAME", "FILES_BUCKET_NAME", "SEARCH_VECTOR_BUCKET_NAME", "EMBED_PROFILE_ARN", "EMBED_REGION",
		"RERANK_PROFILE_ARN", "RERANK_REGION", "LIVE_CHANNELS", "LIVE_HOST",
	}
	for _, name := range names {
		t.Setenv(name, "made-up")
	}
	if handler, err := New(t.Context()); err != nil || handler == nil || handler.listeners == nil {
		t.Errorf("New returned the error %v, or no handler or listeners", err)
	}
	for _, missing := range names {
		t.Run("without "+missing, func(t *testing.T) {
			t.Setenv(missing, "")
			if _, err := New(t.Context()); err == nil {
				t.Error("New returned no error")
			}
		})
	}
}
