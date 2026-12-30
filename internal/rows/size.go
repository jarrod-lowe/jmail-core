package rows

import "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

// MaxSize is the most bytes that DynamoDB takes in one row.
const MaxSize = 400 << 10

// Size is how many bytes DynamoDB counts for a row: the names and the values.
func Size(item Item) int {
	total := 0
	for name, value := range item {
		total += len(name) + ValueSize(value)
	}
	return total
}

// ValueSize is how many bytes DynamoDB counts for a value. A list or a map has 3 bytes of its own, and 1 for each thing
// in it. AWS says that a number has about 1 byte for each 2 digits, and 1 more. This is never less.
func ValueSize(value types.AttributeValue) int {
	switch v := value.(type) {
	case *types.AttributeValueMemberS:
		return len(v.Value)
	case *types.AttributeValueMemberB:
		return len(v.Value)
	case *types.AttributeValueMemberN:
		return len(v.Value)/2 + 2
	case *types.AttributeValueMemberM:
		return 3 + len(v.Value) + Size(v.Value)
	case *types.AttributeValueMemberL:
		total := 3 + len(v.Value)
		for _, one := range v.Value {
			total += ValueSize(one)
		}
		return total
	case *types.AttributeValueMemberBOOL, *types.AttributeValueMemberNULL:
		return 1
	default:
		return MaxSize // core stores no other kind, so such a row looks too big
	}
}
