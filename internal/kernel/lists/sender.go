package lists

import (
	"cmp"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// NewestIn is, in a thread's row, what its newest message that came in says of its sender, for Sender to read, with the
// position of that message. A thread has none until one comes in. Nor has one from before step 5.8, until the next does.
const NewestIn = "newestIn"

// The names in it, and in the row of a message.
const (
	senderKind = "senderKind"
	about      = "about"
)

// SenderOf gives the parts of a message's row that Sender reads.
func SenderOf(message rows.Item) rows.Item {
	parts := rows.Item{}
	for _, name := range []string{senderKind, about} {
		if value := message[name]; value != nil {
			parts[name] = value
		}
	}
	return parts
}

// Sender says what sort of sender there is, and what the message is about, if anything. The value is a thread's NewestIn, or
// the row of a message as one.
func Sender(value types.AttributeValue) (contract.SenderKind, *contract.About) {
	from := fields(value)
	kind := contract.SenderKind(cmp.Or(text(from[senderKind]), string(contract.SenderUnknown)))
	return kind, About(from[about])
}

// About reads what a message is about, in a row, or gives nil if there is nothing.
func About(value types.AttributeValue) *contract.About {
	if value == nil {
		return nil
	}
	is := fields(value)
	return &contract.About{
		Key: text(is["key"]), Name: text(is["name"]), State: contract.State(text(is["state"])), Says: text(is["says"]), Link: text(is["link"]),
	}
}

func fields(value types.AttributeValue) rows.Item {
	if v, ok := value.(*types.AttributeValueMemberM); ok {
		return v.Value
	}
	return nil
}
