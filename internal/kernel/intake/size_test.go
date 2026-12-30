package intake

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// size is how DynamoDB counts a row: the names and the values, with 3 bytes for each list or map and 1 for
// each thing in one.
func size(t *testing.T, item rows.Item) int {
	t.Helper()
	total := 0
	for name, value := range item {
		total += len(name) + valueSize(t, value)
	}
	return total
}

func valueSize(t *testing.T, value types.AttributeValue) int {
	t.Helper()
	switch v := value.(type) {
	case *types.AttributeValueMemberS:
		return len(v.Value)
	case *types.AttributeValueMemberB:
		return len(v.Value)
	case *types.AttributeValueMemberN:
		return len(v.Value)/2 + 2
	case *types.AttributeValueMemberM:
		return 3 + len(v.Value) + size(t, v.Value)
	case *types.AttributeValueMemberL:
		total := 3 + len(v.Value)
		for _, one := range v.Value {
			total += valueSize(t, one)
		}
		return total
	default:
		t.Fatalf("a value is a %T", value)
		return 0
	}
}
