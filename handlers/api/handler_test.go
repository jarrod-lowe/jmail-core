package api

import "testing"

func TestNewNeedsTheTableName(t *testing.T) {
	for name, tc := range map[string]struct {
		table   string
		refused bool
	}{
		"with a name":    {table: "jmail-core-test-main"},
		"without a name": {refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MAIN_TABLE_NAME", tc.table)
			handler, err := New(t.Context())
			if refused := err != nil; refused != tc.refused {
				t.Fatalf("New returned the error %v", err)
			}
			if !tc.refused && handler == nil {
				t.Error("New returned no handler")
			}
		})
	}
}
