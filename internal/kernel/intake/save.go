package intake

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/files"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/repeats"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	firstSave  = 1   // the number of a message's first save
	maxPreview = 500 // characters, as in the contract
)

// The names in the row of a message that only one that was written here has.
const (
	requestHash  = "request"      // the hash of the request that made it
	wantedThread = "wantedThread" // the thread that it asked for
	writtenBy    = "writtenBy"    // the ID of the user
	saves        = "saves"        // how many times it was saved
	editedAt     = "editedAt"     // when it was last changed, if it was
	editedBy     = "editedBy"     // the ID of the user who did
)

// madeVersion is, in the row of a request, the version of the message's content that it made.
const madeVersion = "version"

// ErrGone is the error for a repeat of a request whose message isn't there any more.
var ErrGone = errors.New("the message that the request made is gone")

// Writing is a message that a person wrote. Whoever calls has checked it against the form of its type, and says in Refusal what
// came of that.
type Writing struct {
	Key          string // the client's own for the request
	User         string // the ID of the person
	WantedThread string // the ID of the thread that it is for, or empty
	Subject      string
	Text         string // plain
	Refusal      error  // why no such message may be stored now, or nil. A repeat gets the one that was stored before all the same
}

// saved is what a delivery of such a message has besides.
type saved struct {
	Writing
	request []byte    // the hash of it
	file    []byte    // what is in the file with its envelope, as the last attempt has it
	version string    // of the content that the request made
	save    int64     // how many times it was saved, with this
	edited  time.Time // when it was last changed, or zero
	editor  string    // the ID of the user who did
}

// addTo puts in the message's row what only such a message has.
func (s *saved) addTo(message rows.Item) {
	message[requestHash] = &types.AttributeValueMemberB{Value: s.request}
	message[writtenBy] = rows.Text(s.User)
	message[saves] = rows.Number(s.save)
	if s.WantedThread != "" {
		message[wantedThread] = rows.Text(s.WantedThread)
	}
}

// Save stores a message that a person wrote, of a type that only saves, in the thread and the place that the rules decide.
// None of the type's code runs. The listeners hear of the thread.
//
// The same request again changes nothing, and gives the same message, however late. A key that came with another request is
// repeats.ErrKeyUsed. After any other error the message may have been stored, and it can be called again.
func (i *Intake) Save(ctx context.Context, listeners commit.Listeners, of contract.Manifest, w Writing) (Committed, error) {
	request, err := repeats.Hash(struct{ Call, Type, WantedThread, Subject, Text string }{
		"messages", of.Type, w.WantedThread, w.Subject, w.Text,
	})
	if err != nil {
		return Committed{}, errors.New("a request for a message can't be hashed") // the cause could have a part of it
	}
	d := delivery{
		Intake: i, kind: of.Type, audience: of.Audience, message: MessageID(i.account, of.Type, w.Key), gave: map[string]rows.Item{},
		saved: &saved{Writing: w, request: request, save: firstSave},
	}
	stored, err := d.cameBefore(ctx)
	if err != nil {
		return Committed{}, err
	}
	if !stored && w.Refusal != nil {
		return Committed{}, w.Refusal
	}
	content, err := d.write()
	if err != nil {
		return Committed{}, err
	}
	committed, err := d.commitSave(ctx, listeners, content, !stored, d.save)
	if err != nil {
		return Committed{}, err
	}
	if d.added {
		slog.InfoContext(ctx, "saved a message", "message", d.message, "correlation_id", d.envelope.DeliveryID)
	}
	return committed, nil
}

// commitSave stores the content.json, if it is new, and makes one change, with the envelope after it.
func (d *delivery) commitSave(
	ctx context.Context, listeners commit.Listeners, content []byte, isNew bool, change func(context.Context, *commit.Tx) (string, error),
) (Committed, error) {
	if isNew {
		name := files.Name(d.account, d.message, d.files[0].ID, d.files[0].SHA256)
		if err := d.addFile(ctx, name, d.files[0].MediaType, content); err != nil {
			return Committed{}, err
		}
	}
	committed := Committed{MessageID: d.message}
	err := commit.New(d.dynamo, d.table, d.account, listeners).Do(ctx, func(ctx context.Context, tx *commit.Tx) error {
		var err error
		committed.ThreadID, err = change(ctx, tx)
		return err
	})
	if err != nil {
		return Committed{}, err
	}
	committed.Version = d.saved.version
	// After the commit, so that no file tells of a message that was never stored. If this never happens, a repeat does it.
	if d.saved.file != nil {
		if err := d.addFile(ctx, files.OfMessage(d.account, d.message)+d.kept, "application/json", d.saved.file); err != nil {
			return Committed{}, err
		}
	}
	return committed, nil
}

// cameBefore says whether the message is stored already, or gives the error for a key that came with another request. The commit
// checks this again. Here it is so that what a refused request says isn't left in a file.
func (d *delivery) cameBefore(ctx context.Context) (bool, error) {
	request, message, err := d.readBefore(ctx)
	if err != nil {
		return false, err
	}
	if _, err := repeats.Is(request, d.saved.request, d.now()); err != nil {
		return false, err
	}
	if message != nil && !d.saved.made(message) {
		return false, repeats.ErrKeyUsed
	}
	return message != nil, nil
}

// readBefore reads the row of the request and that of the message, or nil for each that isn't there.
func (d *delivery) readBefore(ctx context.Context) (request, message rows.Item, err error) {
	var found [2]rows.Item
	for n, key := range []rows.Item{rows.RequestKey(d.account, d.saved.Key), rows.MessageKey(d.account, d.message)} {
		got, err := d.dynamo.GetItem(ctx, &dynamodb.GetItemInput{TableName: &d.table, Key: key, ConsistentRead: aws.Bool(true)})
		if err != nil {
			return nil, nil, fmt.Errorf("read whether the request came before: %w", err)
		}
		found[n] = got.Item
	}
	return found[0], found[1], nil
}

// made says whether the same request made this message. Its row has that for good, and the row of the request for a day.
func (s *saved) made(message rows.Item) bool {
	hash, _ := message[requestHash].(*types.AttributeValueMemberB)
	return hash != nil && bytes.Equal(hash.Value, s.request)
}

// write makes the envelope of the message, and its content.json, which it gives as it is to be stored.
func (d *delivery) write() ([]byte, error) {
	w := d.saved
	d.content = contract.Content{
		ContractVersion: contract.Version, Display: contract.Display{Text: w.Text},
		Text: contract.Text{Subject: w.Subject, Body: w.Text, Full: w.Text},
	}
	data, err := json.Marshal(d.content, json.Deterministic(true))
	if err != nil {
		return nil, errors.New("write content.json") // the cause could have a part of it
	}
	var zipped bytes.Buffer
	z := gzip.NewWriter(&zipped)
	if _, err := z.Write(data); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(zipped.Bytes())
	hash := hex.EncodeToString(sum[:])
	d.files = []File{{
		ID: contentRole, Role: contentRole, Size: int64(zipped.Len()), SHA256: hash, MediaType: "application/gzip",
	}}
	d.envelope = contract.Envelope{
		ContractVersion: contract.Version, DedupeKey: w.Key,
		DeliveryID: d.message, // as it goes in logs, and a client can put anything in its key
		Direction:  contract.DirectionOut, SortAt: d.now().UTC(), SenderVerified: contract.VerifiedUnknown,
		Title: w.Subject, Preview: preview(w.Text), Content: contract.ContentRef{File: contentRole, SHA256: hash},
	}
	d.saved.version, d.vectors = hash, int64(len(chunks.Of(d.envelope, d.content)))
	return zipped.Bytes(), nil
}

// preview is the start of a text, on one line.
func preview(text string) string {
	line := []rune(strings.Join(strings.Fields(text), " "))
	return strings.TrimSpace(string(line[:min(len(line), maxPreview)]))
}

// save is one attempt at the transaction. It gives the message's thread.
func (d *delivery) save(ctx context.Context, tx *commit.Tx) (string, error) {
	d.added, d.saved.file = false, nil
	before, err := get(ctx, tx, rows.RequestKey(d.account, d.saved.Key))
	if err != nil {
		return "", err
	}
	repeat, err := repeats.Is(before, d.saved.request, d.now())
	if err != nil {
		return "", err
	}
	message, err := get(ctx, tx, rows.MessageKey(d.account, d.message))
	switch {
	case err != nil:
		return "", err
	case message != nil:
		if !d.saved.made(message) {
			return "", repeats.ErrKeyUsed
		}
		if repeat && before[madeVersion] != nil {
			d.saved.version = text(before[madeVersion])
		} else if numberOf(message[saves]) == firstSave { // another version of this code may have zipped it
			d.saved.version = versionOf(message)
		}
		return d.storedBefore(message)
	case repeat:
		return "", ErrGone
	case d.saved.Refusal != nil:
		return "", d.saved.Refusal
	}
	thread, err := d.addMessage(ctx, tx)
	if err != nil {
		return "", err
	}
	d.putRequest(tx)
	return thread, nil
}

// putRequest remembers the request.
func (d *delivery) putRequest(tx *commit.Tx) {
	row := repeats.Row(d.account, d.saved.Key, d.saved.request, d.now())
	row[madeVersion] = rows.Text(d.saved.version)
	tx.Put(row)
}

// storedBefore gives the thread of the message, for a request that changes nothing. If the message still says what the request
// made it say, its envelope is stored again, in case that didn't happen then.
func (d *delivery) storedBefore(message rows.Item) (string, error) {
	thread := text(message[threadID])
	content, ok := contentOf(message)
	if !ok {
		return "", errors.New("the row of a message doesn't say which its content.json is")
	}
	if content.SHA256 != d.saved.version {
		return thread, nil
	}
	d.takeFrom(message)
	d.files, d.envelope.Content.SHA256 = []File{content}, content.SHA256
	file, err := d.keep(thread)
	if err != nil {
		return "", err
	}
	if d.kept == text(message["envelope"]) {
		d.saved.file = file
	}
	return thread, nil
}

// takeFrom takes from the row of a message what its envelope has besides what the message says.
func (d *delivery) takeFrom(message rows.Item) {
	d.kind, d.envelope.DedupeKey, d.envelope.SortAt = text(message["type"]), text(message["dedupeKey"]), cameAt(message, d.envelope.SortAt)
	s := d.saved
	s.User, s.WantedThread, s.save, s.editor = text(message[writtenBy]), text(message[wantedThread]), numberOf(message[saves]), text(message[editedBy])
	s.edited = time.Time{}
	if at, err := time.Parse(time.RFC3339Nano, text(message[editedAt])); err == nil {
		s.edited = at
	}
}

// contentOf gives the content.json that a message has now.
func contentOf(message rows.Item) (File, bool) {
	content := promisedFiles(rows.Item{"files": listOf([]types.AttributeValue{message["content"]})})
	if len(content) != 1 {
		return File{}, false
	}
	return content[0], true
}

// versionOf is which version of its content a message has: the hash of that file.
func versionOf(message rows.Item) string {
	content, _ := contentOf(message)
	return content.SHA256
}
