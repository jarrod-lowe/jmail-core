package api

import "testing"

func TestNewNeedsItsNames(t *testing.T) {
	for name, tc := range map[string]struct {
		table, bucket string
		refused       bool
	}{
		"with both":            {table: "jmail-core-test-main", bucket: "made-up-files"},
		"without the table's":  {bucket: "made-up-files", refused: true},
		"without the bucket's": {table: "jmail-core-test-main", refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MAIN_TABLE_NAME", tc.table)
			t.Setenv("FILES_BUCKET_NAME", tc.bucket)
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
