package rows

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func TestSize(t *testing.T) {
	for name, tc := range map[string]struct {
		value types.AttributeValue
		want  int
	}{
		"text":    {Text("é1"), 3},
		"number":  {Number(-12345), 5},
		"bytes":   {&types.AttributeValueMemberB{Value: []byte{1, 2}}, 2},
		"boolean": {&types.AttributeValueMemberBOOL{}, 1},
		"list":    {&types.AttributeValueMemberL{Value: []types.AttributeValue{Text("ab"), Text("c")}}, 8},
		"map":     {&types.AttributeValueMemberM{Value: Item{"ab": Text("c")}}, 7},
		"a set":   {&types.AttributeValueMemberSS{Value: []string{"a"}}, MaxSize},
	} {
		if got := Size(Item{"x": tc.value}); got != tc.want+1 {
			t.Errorf("%s: a row with it has %d bytes, not %d", name, got, tc.want+1)
		}
	}
}
