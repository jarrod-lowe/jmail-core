package searchindex

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/document"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
)

// The fields that a search can have as a filter. Every vector has them, but for msg_subject, as Subject is searched too.
const (
	messageField      = "msg"
	chunkField        = "chunk"
	kindField         = "kind" // kindBody or kindSubject
	typeField         = "type"
	dateField         = "date" // seconds since 1970
	fromField         = "from" // each as AddressValue gives it
	toField           = "to"
	otherSubjectField = "msg_subject" // the subject, on the vectors that don't have the text
)

const (
	kindBody    = "body"
	kindSubject = "subject"
)

// What AWS takes for one vector, less 1 KiB, as it doesn't say how it counts.
const (
	maxMetadata   = 99 * 1024
	maxFilterable = 39 * 1024
	maxString     = 2 * 1024  // for one that can be a filter
	maxBody       = 32 * 1024 // as in the search trial, as the body is there twice
	leastWords    = 4 * 1024  // Codes and Joined are cut to no less than this before the body is cut
)

// putAtOnce is how many vectors go in one request. AWS takes 500, and 20 MiB, which 100 of the largest are well within. They
// are enough for AWS's least charge for a request, which is that of 128 KB.
const putAtOnce = 100

// Message is what the index has of a message, apart from its vectors.
type Message struct {
	ID           string
	Type         string
	At           time.Time
	Participants []contract.Participant
	Subject      string
	Text         string // all that it says, with quotes and signatures
}

// AddressValue is how the index has an address, for a filter. An address of one kind can look like that of another.
func AddressValue(a contract.Address) string { return cutTo(maxString, a.Kind+"#"+a.Value) }

// Put stores the vectors of a message, one for each of its chunks and in their order. What was there of it is replaced. The
// vector with the text comes last, so that a message that can be found by its words is all there.
//
// An error has nothing of what AWS said but its code.
func Put(
	ctx context.Context, client *s3vectors.Client, bucket, account, language string, m Message, of []chunks.Chunk, vectors [][]float32,
) error {
	if len(of) == 0 || len(of) != len(vectors) {
		return fmt.Errorf("there are %d vectors for %d chunks", len(vectors), len(of))
	}
	name := Name(account)
	filters := m.filters()
	all := make([]types.PutInputVector, 0, len(of))
	for i := len(of) - 1; i >= 0; i-- { // the first chunk has the text
		key := m.ID + "#" + of[i].Key
		var metadata map[string]any
		if i == 0 {
			metadata = m.withText(filters, language)
		} else {
			metadata = m.without(filters, of[i].Key)
		}
		all = append(all, types.PutInputVector{
			Key: &key, Data: &types.VectorDataMemberFloat32{Value: vectors[i]}, Metadata: document.NewLazyDocument(metadata),
		})
	}
	for len(all) > 0 {
		n := min(len(all), putAtOnce)
		_, err := client.PutVectors(ctx, &s3vectors.PutVectorsInput{VectorBucketName: &bucket, IndexName: &name, Vectors: all[:n]})
		if err != nil {
			return fmt.Errorf("store the vectors of a message: %w", codeOf(err))
		}
		all = all[n:]
	}
	return nil
}

// deleteAtOnce is how many vectors AWS deletes in one request.
const deleteAtOnce = 500

// Remove removes the vectors of a message that have the keys of these chunks, as far as there are any.
func Remove(ctx context.Context, client *s3vectors.Client, bucket, account, message string, chunks []string) error {
	name := Name(account)
	for some := range slices.Chunk(chunks, deleteAtOnce) {
		keys := make([]string, len(some))
		for i, chunk := range some {
			keys[i] = message + "#" + chunk
		}
		if _, err := client.DeleteVectors(ctx, &s3vectors.DeleteVectorsInput{VectorBucketName: &bucket, IndexName: &name, Keys: keys}); err != nil {
			return fmt.Errorf("remove vectors of a message: %w", codeOf(err))
		}
	}
	return nil
}

// filters are the fields that all the message's vectors have, without the chunk. A long list of addresses is cut to fit, and
// the senders come first.
func (m Message) filters() map[string]any {
	fields := map[string]any{
		messageField: m.ID, typeField: m.Type, dateField: m.At.Unix(),
		// Of both names for the subject, and both kinds, the longer ones, as the lists have to fit beside either.
		otherSubjectField: cutTo(maxString, m.Subject), kindField: kindSubject, chunkField: 1_000_000,
		fromField: []string{}, toField: []string{},
	}
	left := maxFilterable - size(fields)
	for _, list := range []struct {
		field string
		is    func(contract.Role) bool
	}{
		{fromField, func(r contract.Role) bool { return r == contract.RoleFrom }},
		{toField, func(r contract.Role) bool { return r != contract.RoleFrom }},
	} {
		var addresses []string
		had := map[string]bool{}
		for _, p := range m.Participants {
			value := AddressValue(p.Address)
			if !list.is(p.Role) || had[value] {
				continue
			}
			needs := size(value) + 1 // and a comma
			if needs > left {
				break
			}
			had[value] = true
			left -= needs
			addresses = append(addresses, value)
		}
		if delete(fields, list.field); len(addresses) > 0 {
			fields[list.field] = addresses
		}
	}
	return fields
}

// without is for a vector that doesn't have the text. The one of the subject alone counts as chunk 0, as in the search trial.
func (m Message) without(filters map[string]any, chunk string) map[string]any {
	fields := maps.Clone(filters)
	number, err := strconv.Atoi(chunk)
	if err != nil {
		fields[chunkField], fields[kindField] = 0, kindSubject
		return fields
	}
	fields[chunkField], fields[kindField] = number, kindBody
	return fields
}

// withText is for the one vector that has the text. If it were on others too, each would count as a message of its own. What
// is too long is cut, the codes first, then the joined words, and then the body.
func (m Message) withText(filters map[string]any, language string) map[string]any {
	fields := m.without(filters, "0")
	delete(fields, otherSubjectField)
	fields[Subject] = cutTo(maxString, m.Subject)
	if name := m.sender(); name != "" {
		fields[Sender] = name
	}
	said := m.Subject + "\n" + m.Text
	words := map[string]string{Codes: codesIn(said), Joined: joinedIn(said)}
	body := cutTo(maxBody, m.Text)
	bodies := 1
	if rulesOf(language) != "" {
		bodies = 2
	}
	for {
		for name, text := range words {
			if delete(fields, name); text != "" {
				fields[name] = text
			}
		}
		if fields[BodyExact] = body; bodies == 2 {
			fields[Body] = body
		}
		over := size(fields) - maxMetadata
		switch {
		case over <= 0:
			return fields
		case len(words[Codes]) > leastWords:
			words[Codes] = wordsTo(max(leastWords, len(words[Codes])-over), words[Codes])
		case len(words[Joined]) > leastWords:
			words[Joined] = wordsTo(max(leastWords, len(words[Joined])-over), words[Joined])
		default:
			body = cutTo(max(0, len(body)-over/bodies-64), body)
		}
	}
}

// sender is what the first sender is called, as the start of every chunk has it.
func (m Message) sender() string {
	for _, p := range m.Participants {
		if p.Role == contract.RoleFrom {
			return cutTo(maxString, p.Name)
		}
	}
	return ""
}

// size is how many bytes a value takes as JSON, which is how the trial found that AWS counts, or nearly.
func size(value any) int {
	data, err := json.Marshal(value)
	if err != nil { // only text that isn't UTF-8 does this, and a message's comes from JSON
		return maxMetadata
	}
	return len(data)
}

// cutTo is the start of a text, up to so many bytes, with no part of a character at its end.
func cutTo(bytes int, text string) string {
	if len(text) <= bytes {
		return text
	}
	return strings.ToValidUTF8(text[:bytes], "")
}

// wordsTo is the same, with no part of a word at its end, as that would be another word.
func wordsTo(bytes int, words string) string {
	if len(words) <= bytes {
		return words
	}
	return words[:max(0, strings.LastIndexByte(words[:bytes+1], ' '))]
}
