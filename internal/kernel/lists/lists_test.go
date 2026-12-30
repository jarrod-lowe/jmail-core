package lists

import (
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

func thread(unread bool, labels ...string) rows.Item {
	on := rows.Item{}
	for _, label := range labels {
		on[label] = Entry("core", 1)
	}
	return rows.Item{
		Labels: &types.AttributeValueMemberM{Value: on}, "unread": &types.AttributeValueMemberBOOL{Value: unread},
	}
}

func TestOf(t *testing.T) {
	for name, tc := range map[string]struct {
		thread rows.Item
		want   []string
	}{
		"no thread":              {nil, nil},
		"before threads had any": {rows.Item{"unread": &types.AttributeValueMemberBOOL{Value: true}}, nil},
		"unread":                 {thread(true, "inbox"), []string{"all", "inbox", "unread"}},
		"read":                   {thread(false, "inbox"), []string{"all", "inbox"}},
		"another label":          {thread(false, "archive", "l1"), []string{"all", "archive", "l1"}},
		"trash":                  {thread(true, "trash", "l1"), []string{"l1", "trash", "unread"}},
		"spam":                   {thread(false, "spam"), []string{"spam"}},
	} {
		if got := of(tc.thread); !slices.Equal(got, tc.want) {
			t.Errorf("%s: the lists are %q, not %q", name, got, tc.want)
		}
	}
}

// Clients work this out too, so it can't change. It is the example in DATA-MODEL.md, which sha256sum gives as well.
func TestFingerprint(t *testing.T) {
	if got := uint64(Fingerprint("t1", "r1")); got != 0x7b6036dd0a6e6eaf {
		t.Errorf("the fingerprint is %#x", got)
	}
}
