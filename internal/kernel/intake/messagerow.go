package intake

import (
	"cmp"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/unread"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// The names that more than one place uses, in the row of a message.
const (
	threadID    = "thread"
	deliveryIDs = "deliveryIds"
	deliveredTo = "deliveredTo"
	alsoIn      = "alsoIn"   // another thread that its keys lead to, for whoever merges threads
	threadBy    = "threadBy" // the rule that chose its thread, or core
	vectors     = "vectors"  // how many it has in the search index, and in a day's row, how many the day's messages have
	placeBy     = "placeBy"  // the same for the place that it moved its thread to. If it didn't, there is none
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
	if d.saved != nil {
		d.saved.addTo(item)
	}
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

// The names in a thread's row of what puts its messages in order. Each is the position of a message.
// A search takes the messages of a short thread from the first two and the count, so whatever removes a message changes them too.
const (
	first  = "first"
	last   = "last"
	lastIn = "lastIn" // the one that came to the account last, whatever its time
)

// arrived is, in the row of a message that came in and in that of its place in the thread, its number: 1 for the first that
// came in to the thread, and then the next, whatever time it has. In a thread's row it is that of the last. See
// lists.Arrived for the threads that have none.
const arrived = "arrived"

// youWrote is in the row of a thread in which the account has written to somebody.
const youWrote = "youWrote"

// onlyPrivate is in the row of a thread that holds nothing but private messages which its people wrote: see isQuiet.
const onlyPrivate = "onlyPrivate"

// onlyFrom is in the row of a thread if everything that came in is from one address, and that is sure: the address. If a
// message came in and there is none, that isn't so, or the thread is from before step 5.4.
const onlyFrom = "onlyFrom"

// sender is the address that the message is from, if its type vouches for it.
func (d *delivery) sender() (contract.Address, bool) {
	senders := d.senders()
	if d.envelope.SenderVerified != contract.VerifiedYes || len(senders) != 1 {
		return contract.Address{}, false
	}
	return senders[0].Address, true
}

// senders are those whom the message says that it is from.
func (d *delivery) senders() (senders []contract.Participant) {
	for _, p := range d.envelope.Participants {
		if p.Role == contract.RoleFrom {
			senders = append(senders, p)
		}
	}
	return senders
}

// addressOf reads an address in a thread's row. It has more than these in some places.
func addressOf(value types.AttributeValue) contract.Address {
	address := fields(value)
	return contract.Address{Kind: text(address["kind"]), Value: text(address["value"])}
}

// addTo changes a thread's row to have this message too. The row comes out the same whichever message came first. It
// mustn't change what is inside a value, as the row from before has that too.
//
// Only the numbers, those of the unread messages among them, go by which message came first. A message that comes in is unread
// whatever its time, unless a rule marked it read, and the others stay as they are.
func (d *delivery) addTo(thread rows.Item, contentRev string, number int64, read bool) {
	e := d.envelope
	in := e.Direction == contract.DirectionIn
	at := rows.Position(e.SortAt, d.message)
	isNew, quiet := thread["count"] == nil, d.isQuiet()
	switch {
	case isNew && quiet:
		thread[onlyPrivate] = &types.AttributeValueMemberBOOL{Value: true}
	case !quiet && thread[onlyPrivate] != nil: // the first that isn't takes the place of them all
		for _, name := range []string{onlyPrivate, first, last} {
			delete(thread, name)
		}
	}
	if !quiet || thread[onlyPrivate] != nil {
		d.show(thread, at)
	}
	// Its people are those who wrote to the account. Until somebody has, they are those the account wrote to.
	people := list(thread["people"])
	if in && thread[lastIn] == nil {
		people = nil
	}
	if in || thread[lastIn] == nil {
		people = newestPeople(append(d.people(at), people...))
	}
	thread["people"] = listOf(people)
	if in {
		from, sure := d.sender()
		switch {
		case !sure || thread[lastIn] != nil && addressOf(thread[onlyFrom]) != from:
			delete(thread, onlyFrom)
		default:
			thread[onlyFrom] = mapValue(rows.Item{"kind": rows.Text(from.Kind), "value": rows.Text(from.Value)})
		}
	}
	if in {
		thread[lastIn] = rows.Text(at)
		numbers := unread.Of(thread) // before the thread has the number of this one
		if !read {
			numbers = numbers.With(number)
		}
		numbers.Save(thread)
	}
	thread[arrived] = rows.Number(number)
	if !in && d.audience == contract.AudienceParticipants {
		thread[youWrote] = &types.AttributeValueMemberBOOL{Value: true}
	}
	thread["count"] = oneMore(thread["count"])
	counts := maps.Clone(fields(thread["types"]))
	if counts == nil {
		counts = rows.Item{}
	}
	counts[d.kind] = oneMore(counts[d.kind])
	thread["types"] = mapValue(counts)
	thread["contentRev"] = rows.Text(contentRev)
}

// isQuiet says whether the message is a private one that somebody wrote here, such as a note. It doesn't change what a list shows
// of its thread, nor where, unless the thread holds only such messages. "Messages to be done" in ORGANISING.md says so.
func (d *delivery) isQuiet() bool {
	return d.envelope.Direction != contract.DirectionIn && d.audience == contract.AudienceAccount
}

// show puts in a thread's row what a list shows of this message, which is at this position, if it is the oldest or the newest.
func (d *delivery) show(thread rows.Item, at string) {
	e := d.envelope
	if was := text(thread[first]); was == "" || at < was {
		thread[first], thread["subject"] = rows.Text(at), rows.Text(e.Title)
	}
	if at > text(thread[last]) {
		thread[last], thread["preview"] = rows.Text(at), rows.Text(e.Preview)
		thread["lastAt"] = rows.Number(e.SortAt.UnixMilli())
	}
}

// sentBy changes a thread's row to say who the message is from and what it is about, if it is the newest that came in. As in
// addTo, that goes by its time, and not by which came first.
func (d *delivery) sentBy(thread, message rows.Item) {
	at := rows.Position(d.envelope.SortAt, d.message)
	if d.envelope.Direction != contract.DirectionIn || at < text(fields(thread[lists.NewestIn])[last]) {
		return
	}
	newest := lists.SenderOf(message)
	newest[last] = rows.Text(at)
	thread[lists.NewestIn] = mapValue(newest)
}

// people are the first few who wrote the message, or whom it went to if it is from the account, with its position.
func (d *delivery) people(at string) []types.AttributeValue {
	in := d.envelope.Direction == contract.DirectionIn
	var people []types.AttributeValue
	for _, p := range d.envelope.Participants {
		if (p.Role == contract.RoleFrom) != in {
			continue
		}
		person := rows.Item{"kind": rows.Text(p.Address.Kind), "value": rows.Text(p.Address.Value), last: rows.Text(at)}
		if p.Name != "" {
			person["name"] = rows.Text(p.Name)
		}
		if people = newestPeople(append(people, mapValue(person))); len(people) == maxPeople {
			break
		}
	}
	return people
}

// newestPeople are the few whose last message is the newest, each once, as that message has them. Those of one message
// stay in order.
func newestPeople(people []types.AttributeValue) []types.AttributeValue {
	slices.SortStableFunc(people, func(a, b types.AttributeValue) int {
		return cmp.Compare(text(fields(b)[last]), text(fields(a)[last]))
	})
	had := map[contract.Address]bool{}
	people = slices.DeleteFunc(people, func(v types.AttributeValue) bool {
		address := addressOf(v)
		twice := had[address]
		had[address] = true
		return twice
	})
	return people[:min(len(people), maxPeople)]
}

func oneMore(value types.AttributeValue) types.AttributeValue {
	return rows.Number(numberOf(value) + 1)
}

// numberOf is 0 if there is none.
func numberOf(value types.AttributeValue) int64 {
	n, _ := value.(*types.AttributeValueMemberN)
	if n == nil {
		return 0
	}
	is, _ := strconv.ParseInt(n.Value, 10, 64) // core wrote it
	return is
}

func mapValue(item rows.Item) types.AttributeValue { return &types.AttributeValueMemberM{Value: item} }

func fields(value types.AttributeValue) rows.Item {
	if v, ok := value.(*types.AttributeValueMemberM); ok {
		return v.Value
	}
	return nil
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
