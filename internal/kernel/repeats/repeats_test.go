package repeats

import (
	"errors"
	"testing"
	"time"

	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func TestIs(t *testing.T) {
	now := time.Unix(1798589700, 0)
	one, err := Hash(struct{ Call, Name string }{"made up", "one"})
	if err != nil {
		t.Fatal(err)
	}
	two, err := Hash(struct{ Call, Name string }{"made up", "two"})
	if err != nil {
		t.Fatal(err)
	}
	row := Row("a1", "k1", one, now)
	for name, tc := range map[string]struct {
		row     rows.Item
		request []byte
		after   time.Duration
		want    bool
		err     error
	}{
		"no row":                       {nil, one, 0, false, nil},
		"the same":                     {row, one, 24*time.Hour - time.Second, true, nil},
		"another":                      {row, two, 24*time.Hour - time.Second, false, ErrKeyUsed},
		"the same, a day later":        {row, one, 24 * time.Hour, false, nil},
		"another, a day later":         {row, two, 24 * time.Hour, false, nil},
		"the same, before DynamoDB is": {row, one, 72 * time.Hour, false, nil},
	} {
		if got, err := Is(tc.row, tc.request, now.Add(tc.after)); got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: it is %t, with the error %v", name, got, err)
		}
	}
	if _, err := Is(rows.RequestKey("a1", "k1"), one, now); err == nil {
		t.Error("a row with nothing in it is taken")
	}
}
