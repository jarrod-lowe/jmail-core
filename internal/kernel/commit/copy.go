package commit

import (
	"slices"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// copyItem shares nothing with the row it copies, so editing one in place leaves the other as it was.
func copyItem(item rows.Item) rows.Item {
	if item == nil {
		return nil
	}
	c := make(rows.Item, len(item))
	for name, value := range item {
		c[name] = copyValue(value)
	}
	return c
}

func copyValue(value types.AttributeValue) types.AttributeValue {
	switch v := value.(type) {
	case *types.AttributeValueMemberS:
		return &types.AttributeValueMemberS{Value: v.Value}
	case *types.AttributeValueMemberN:
		return &types.AttributeValueMemberN{Value: v.Value}
	case *types.AttributeValueMemberBOOL:
		return &types.AttributeValueMemberBOOL{Value: v.Value}
	case *types.AttributeValueMemberNULL:
		return &types.AttributeValueMemberNULL{Value: v.Value}
	case *types.AttributeValueMemberB:
		return &types.AttributeValueMemberB{Value: slices.Clone(v.Value)}
	case *types.AttributeValueMemberSS:
		return &types.AttributeValueMemberSS{Value: slices.Clone(v.Value)}
	case *types.AttributeValueMemberNS:
		return &types.AttributeValueMemberNS{Value: slices.Clone(v.Value)}
	case *types.AttributeValueMemberBS:
		c := slices.Clone(v.Value)
		for i := range c {
			c[i] = slices.Clone(c[i])
		}
		return &types.AttributeValueMemberBS{Value: c}
	case *types.AttributeValueMemberL:
		c := slices.Clone(v.Value)
		for i := range c {
			c[i] = copyValue(c[i])
		}
		return &types.AttributeValueMemberL{Value: c}
	case *types.AttributeValueMemberM:
		return &types.AttributeValueMemberM{Value: copyItem(v.Value)}
	default:
		return value // there is no other kind
	}
}
