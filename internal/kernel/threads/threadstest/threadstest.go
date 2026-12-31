// Package threadstest stores made-up messages, as intake stores real ones, for tests of what reads them.
package threadstest

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/awstest"
	"github.com/jarrod-lowe/jmail-core/internal/dynamotest"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

// The names of the table and the bucket. The stand-ins take any.
const (
	Table  = "main"
	Bucket = "files"
)

// At is when the first message arrives. Each one after it is a minute later.
var At = time.Date(2026, 12, 30, 0, 15, 0, 123e6, time.UTC)

// World is a made-up AWS with one account in it.
type World struct {
	t       testing.TB
	account string
	stored  int
	Config  aws.Config
	Files   *awstest.Bucket
}

// New makes one with no messages.
func New(t testing.TB, account string) *World {
	t.Helper()
	return NewOn(t, account, dynamotest.NewTable(t, dynamotest.Faults{}))
}

// NewOn makes one whose rows are in this DynamoDB, or stand-in for it.
func NewOn(t testing.TB, account string, dynamo http.Handler) *World {
	t.Helper()
	w := &World{t: t, account: account, Files: awstest.NewBucket()}
	w.Config = awstest.New(t, dynamo, w.Files).Config()
	w.Put(rows.SettingsItem(account, rows.Settings{Name: "Made up", Language: "en"}))
	return w
}

// Store stores a message that says this. The change, if there is one, is to its envelope and its files.
func (w *World) Store(content contract.Content, change func(*contract.Envelope, *[]intake.File)) intake.Committed {
	w.t.Helper()
	content.ContractVersion = contract.Version
	data, err := json.Marshal(content)
	w.must(err)
	var zipped bytes.Buffer
	z := gzip.NewWriter(&zipped)
	_, err = z.Write(data)
	w.must(err)
	w.must(z.Close())
	uploads := map[string][]byte{"content": zipped.Bytes(), "raw": []byte("made up")}
	files := []intake.File{file("raw", "raw", uploads["raw"]), file("content", "content", uploads["content"])}
	e := contract.Envelope{
		ContractVersion: contract.Version, DedupeKey: fmt.Sprint("made-up-", w.stored), DeliveryID: "d1",
		Direction: contract.DirectionIn, SortAt: At.Add(time.Duration(w.stored) * time.Minute), Title: "Made up",
		SenderVerified: contract.VerifiedUnknown,
	}
	if change != nil {
		change(&e, &files)
	}
	for _, f := range files {
		if f.ID == "content" {
			e.Content = contract.ContentRef{File: f.ID, SHA256: f.SHA256}
			continue
		}
		if data := uploads[f.ID]; data == nil { // the change added it, and it is empty
			uploads[f.ID] = []byte{}
		}
		name := ""
		if f.ID != "raw" {
			name = f.ID + ".txt"
		}
		e.Files = append(e.Files, contract.File{ID: f.ID, Role: contract.FileRole(f.Role), Name: name})
	}
	w.stored++
	in := intake.New(w.Config, w.Config, Table, Bucket, w.account)
	prepared, err := in.Prepare(w.t.Context(), "madeup", e.DedupeKey, files)
	w.must(err)
	for _, u := range prepared.Uploads {
		request, err := http.NewRequestWithContext(w.t.Context(), http.MethodPut, u.URL, bytes.NewReader(uploads[u.ID]))
		w.must(err)
		for name, value := range u.Headers {
			request.Header.Set(name, value)
		}
		reply, err := http.DefaultClient.Do(request)
		w.must(err)
		w.must(reply.Body.Close())
		if reply.StatusCode != http.StatusOK {
			w.t.Fatalf("the upload's status is %d", reply.StatusCode)
		}
	}
	committed, err := in.Commit(w.t.Context(), commit.Nobody, madeuptype.Manifest("madeup"), e)
	for try := 0; errors.Is(err, commit.ErrConflict) && try < 50; try++ { // as the type would, after losing to others every time
		committed, err = in.Commit(w.t.Context(), commit.Nobody, madeuptype.Manifest("madeup"), e)
	}
	w.must(err)
	return committed
}

// File is an empty file, for a change to add.
func File(id, role string) intake.File { return file(id, role, nil) }

func file(id, role string, data []byte) intake.File {
	hash := sha256.Sum256(data)
	return intake.File{ID: id, Role: role, Size: int64(len(data)), SHA256: hex.EncodeToString(hash[:]), MediaType: "text/plain"}
}

// Join puts messages in one thread, in the order that they arrived in. Core can't do so itself until step 4.4 of
// docs/design/IMPLEMENTATION-PLAN.md.
func (w *World) Join(thread string, messages ...string) {
	w.t.Helper()
	for i, message := range messages {
		w.Change(message, func(row rows.Item) { row["thread"] = rows.Text(thread) })
		w.Put(rows.MessageInThread(w.account, thread, message, At.Add(time.Duration(i)*time.Minute)))
	}
}

// ID is a made-up ID that looks like one of core's. That of a greater number sorts later.
func ID(n int) string {
	return strings.Map(func(digit rune) rune { return digit - '0' + 'a' }, fmt.Sprintf("%026d", n))
}

// Copy puts another message in a thread, which says the same as this one. It costs much less than Store.
func (w *World) Copy(message, id, thread string, at time.Time) {
	w.t.Helper()
	w.Change(message, func(row rows.Item) {
		row[rows.PK] = rows.Text(rows.MessagePartition(w.account, id))
		row["thread"], row["sortAt"] = rows.Text(thread), rows.Text(at.Format(time.RFC3339Nano))
	})
	w.Put(rows.MessageInThread(w.account, thread, id, at))
}

// Remove removes a row.
func (w *World) Remove(key rows.Item) {
	w.t.Helper()
	_, err := dynamodb.NewFromConfig(w.Config).TransactWriteItems(w.t.Context(), &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{{Delete: &types.Delete{TableName: aws.String(Table), Key: key}}},
	})
	w.must(err)
}

// MarkRead marks a message as read.
func (w *World) MarkRead(message string) {
	w.t.Helper()
	w.Change(message, func(row rows.Item) { row["read"] = &types.AttributeValueMemberBOOL{Value: true} })
}

// Change changes the row of a message.
func (w *World) Change(message string, change func(rows.Item)) {
	w.t.Helper()
	reply, err := dynamodb.NewFromConfig(w.Config).GetItem(w.t.Context(), &dynamodb.GetItemInput{
		TableName: aws.String(Table), Key: rows.MessageKey(w.account, message), ConsistentRead: aws.Bool(true),
	})
	w.must(err)
	change(reply.Item)
	w.Put(reply.Item)
}

// Put writes a row.
func (w *World) Put(item rows.Item) {
	w.t.Helper()
	_, err := dynamodb.NewFromConfig(w.Config).PutItem(w.t.Context(), &dynamodb.PutItemInput{TableName: aws.String(Table), Item: item})
	w.must(err)
}

func (w *World) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}
