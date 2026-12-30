package intake

import (
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"slices"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// The names that more than one place uses, in the row of a message.
const (
	threadID    = "thread"
	deliveryIDs = "deliveryIds"
	deliveredTo = "deliveredTo"
)

// What a row holds of each long list. The stored envelope has all of it. The bytes are for lists of very long things, and
// keep the row under what DynamoDB takes. The most for participants leaves room for one from with the longest of
// everything.
const (
	maxListed            = 100
	maxParticipantBytes  = 140_000
	maxFileBytes         = 40_000
	maxDeliveredToBytes  = 32_000
	maxDeliveries        = 20
	maxPeople            = 5
	deliveredToCut       = "deliveredToCut"
	participantCountName = "participantCount"
	fileCountName        = "fileCount"
)

// messageRow is the row of a new message: the envelope's fields under their own names, and what core adds.
func (d *delivery) messageRow(thread string) (rows.Item, error) {
	e := d.envelope
	// The senders first, so that a cut list still has them.
	e.Participants = slices.Clone(e.Participants)
	slices.SortStableFunc(e.Participants, func(a, b contract.Participant) int {
		return fromFirst(a) - fromFirst(b)
	})
	data, err := json.Marshal(e)
	var fields map[string]any
	if err == nil {
		err = json.Unmarshal(data, &fields)
	}
	if err != nil {
		return nil, errors.New("make a row of the envelope") // the cause could have a value in it
	}
	item := rows.MessageKey(d.account, d.message)
	for name, value := range fields {
		switch name {
		case "deliveryId", deliveredTo, "files", "content": // below
		default:
			item[name] = attribute(value)
		}
	}
	item["type"] = rows.Text(d.kind)
	item["audience"] = rows.Text(string(d.audience)) // here, so that whatever the type registers later doesn't change it
	item[threadID] = rows.Text(thread)
	item["read"] = &types.AttributeValueMemberBOOL{Value: e.Direction == contract.DirectionOut}
	item[deliveryIDs] = listOf([]types.AttributeValue{rows.Text(e.DeliveryID)})
	item["envelope"] = rows.Text(d.kept)

	item[participantCountName] = rows.Number(int64(len(e.Participants)))
	if participants := list(item["participants"]); len(participants) > 0 {
		item["participants"] = listOf(start(participants, maxParticipantBytes))
	}
	setDeliveredTo(item, texts(e.DeliveredTo))

	byID := map[string]File{}
	for _, f := range d.files {
		byID[f.ID] = f
	}
	files := make([]types.AttributeValue, 0, len(e.Files))
	for _, f := range e.Files {
		value, err := fileValue(byID[f.ID], f.Name)
		if err != nil {
			return nil, err
		}
		files = append(files, value)
	}
	item[fileCountName] = rows.Number(int64(len(files)))
	item["files"] = listOf(start(files, maxFileBytes))
	item["content"], err = fileValue(byID[e.Content.File], "")
	return item, err
}

func fromFirst(p contract.Participant) int {
	if p.Role == contract.RoleFrom {
		return 0
	}
	return 1
}

func fileValue(f File, name string) (types.AttributeValue, error) {
	hash, err := hex.DecodeString(f.SHA256)
	if err != nil {
		return nil, errors.New("the hash of a file isn't hex")
	}
	value := rows.Item{
		"id": rows.Text(f.ID), "role": rows.Text(f.Role), "mediaType": rows.Text(f.MediaType),
		"size": rows.Number(f.Size), "hash": &types.AttributeValueMemberB{Value: hash},
	}
	if f.Charset != "" {
		value["charset"] = rows.Text(f.Charset)
	}
	if name != "" {
		value["name"] = rows.Text(name)
	}
	return &types.AttributeValueMemberM{Value: value}, nil
}

// setDeliveredTo puts these addresses in the message's row, each once. The row says so if they don't all fit.
func setDeliveredTo(message rows.Item, addresses []types.AttributeValue) {
	had := map[string]bool{}
	addresses = slices.DeleteFunc(addresses, func(v types.AttributeValue) bool {
		twice := had[text(v)]
		had[text(v)] = true
		return twice
	})
	fit := start(addresses, maxDeliveredToBytes)
	message[deliveredTo] = listOf(fit)
	if len(fit) < len(addresses) {
		message[deliveredToCut] = &types.AttributeValueMemberBOOL{Value: true}
	}
}

// threadRow is the row of a new thread that has only this message. Its people are those who wrote the message, or those
// it went to if it is from the account.
func (d *delivery) threadRow(key rows.Item, contentRev string) rows.Item {
	e := d.envelope
	in := e.Direction == contract.DirectionIn
	people := []types.AttributeValue{}
	for _, p := range e.Participants {
		if (p.Role == contract.RoleFrom) != in || len(people) == maxPeople {
			continue
		}
		person := rows.Item{"kind": rows.Text(p.Address.Kind), "value": rows.Text(p.Address.Value)}
		if p.Name != "" {
			person["name"] = rows.Text(p.Name)
		}
		people = append(people, &types.AttributeValueMemberM{Value: person})
	}
	key["subject"] = rows.Text(e.Title)
	key["people"] = listOf(people)
	key["preview"] = rows.Text(e.Preview)
	key["unread"] = &types.AttributeValueMemberBOOL{Value: in}
	key["lastAt"] = rows.Number(e.SortAt.UnixMilli())
	key["count"] = rows.Number(1)
	key["types"] = &types.AttributeValueMemberM{Value: rows.Item{d.kind: rows.Number(1)}}
	key["contentRev"] = rows.Text(contentRev)
	// REMOVE IN STEP 5.3 of docs/design/IMPLEMENTATION-PLAN.md, when rules choose the place. Until then every message
	// goes in the inbox: one that is suspect, so that it isn't hidden, and one of the account's own.
	place := lists.Inbox
	key[lists.Labels] = &types.AttributeValueMemberM{Value: rows.Item{place: lists.Entry("core", d.now().UnixMilli())}}
	return key
}

// start is as much of the start of a list as a row holds.
func start(values []types.AttributeValue, bytes int) []types.AttributeValue {
	for n, v := range values {
		if bytes -= rows.ValueSize(v); bytes < 0 || n == maxListed {
			return values[:n]
		}
	}
	return values
}

// attribute is a value of JSON as DynamoDB has it.
func attribute(value any) types.AttributeValue {
	switch v := value.(type) {
	case string:
		return rows.Text(v)
	case bool:
		return &types.AttributeValueMemberBOOL{Value: v}
	case float64:
		return &types.AttributeValueMemberN{Value: strconv.FormatFloat(v, 'g', -1, 64)}
	case []any:
		values := make([]types.AttributeValue, len(v))
		for i := range v {
			values[i] = attribute(v[i])
		}
		return listOf(values)
	case map[string]any:
		values := make(rows.Item, len(v))
		for name := range v {
			values[name] = attribute(v[name])
		}
		return &types.AttributeValueMemberM{Value: values}
	default:
		return &types.AttributeValueMemberNULL{Value: true}
	}
}

func listOf(values []types.AttributeValue) types.AttributeValue {
	if values == nil {
		values = []types.AttributeValue{} // nil would be sent as no value at all
	}
	return &types.AttributeValueMemberL{Value: values}
}

func texts(values []string) []types.AttributeValue {
	list := make([]types.AttributeValue, len(values))
	for i, v := range values {
		list[i] = rows.Text(v)
	}
	return list
}

func list(value types.AttributeValue) []types.AttributeValue {
	if v, ok := value.(*types.AttributeValueMemberL); ok {
		return v.Value
	}
	return nil
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}
