// Package links signs links that download the files of messages. "Files" in PROTOCOL.md describes them.
//
// Its errors never have a link, or anything of a message, in them, so they can be logged.
package links

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/files"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/intake"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"golang.org/x/sync/errgroup"
)

const (
	last = 10 * time.Minute
	// maxAtOnce is how many stored envelopes are read at once. Each can be over 1 MB, and api has little memory.
	maxAtOnce = 4
)

// Wanted is a file that somebody asks for, by the ID that its message gives it.
type Wanted struct{ Message, File string }

// Signed are links to files.
type Signed struct {
	URLs      []string // one for each that was asked for, in that order. It is empty if there is no such file
	ExpiresAt time.Time
}

// Links signs links to the files of one account.
type Links struct {
	table, bucket, account string
	rows                   *dynamodb.Client
	files                  *s3.Client
	signer                 aws.CredentialsProvider
}

// New makes one. The two configs have the credentials for the account's rows and for reading its files. The second also
// signs the links, so none can reach further than it does.
func New(reading, stored aws.Config, table, bucket, account string) *Links {
	return &Links{
		table: table, bucket: bucket, account: account,
		rows: dynamodb.NewFromConfig(reading), files: s3.NewFromConfig(stored), signer: stored.Credentials,
	}
}

// Sign signs a link to each file, for up to 100 messages. It gives none for a message that isn't there, nor for a file
// that the message doesn't have. content.json isn't among those.
func (l *Links) Sign(ctx context.Context, wanted []Wanted) (Signed, error) {
	messages, err := l.read(ctx, wanted)
	if err != nil {
		return Signed{}, err
	}
	signed := Signed{URLs: make([]string, len(wanted))}
	if signed.ExpiresAt, err = files.LinksEnd(ctx, l.signer, time.Now(), last); err != nil {
		return Signed{}, err
	}
	links := s3.NewPresignClient(l.files)
	for i, w := range wanted {
		f, ok := messages[w.Message][w.File]
		if !ok {
			continue
		}
		link, err := links.PresignGetObject(ctx, &s3.GetObjectInput{
			Bucket: &l.bucket, Key: aws.String(files.Name(l.account, w.Message, f.ID, f.SHA256)),
			ResponseContentDisposition: aws.String(disposition(f)),
		}, s3.WithPresignExpires(last))
		if err != nil {
			return Signed{}, errors.New("sign a link to download a file") // the cause could have the file's name
		}
		signed.URLs[i] = link.URL
	}
	return signed, nil
}

// message has a message's files, by their IDs.
type message map[string]intake.NamedFile

// read finds the files of the messages, by the messages' IDs. One that isn't there is left out.
func (l *Links) read(ctx context.Context, wanted []Wanted) (map[string]message, error) {
	asked := map[string][]string{} // the files of each message
	for _, w := range wanted {
		asked[w.Message] = append(asked[w.Message], w.File)
	}
	ids := slices.Sorted(maps.Keys(asked))
	keys := make([]rows.Item, len(ids))
	byPartition := make(map[string]string, len(ids))
	for i, id := range ids {
		keys[i] = rows.MessageKey(l.account, id)
		byPartition[rows.MessagePartition(l.account, id)] = id
	}
	found, err := rows.ReadBatch(ctx, l.rows, l.table, keys, []string{rows.PK, "files", "fileCount", "envelope"})
	if err != nil {
		return nil, fmt.Errorf("the messages of some files: %w", err)
	}
	messages := make([]message, len(found))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(maxAtOnce)
	for i, row := range found {
		id := byPartition[text(row[rows.PK])]
		listed := inRow(row)
		messages[i] = listed
		// The row has only the first files, and the stored envelope all of them.
		missing := slices.ContainsFunc(asked[id], func(file string) bool { _, ok := listed[file]; return !ok })
		if !missing || number(row["fileCount"]) <= int64(len(listed)) {
			continue
		}
		group.Go(func() error {
			all, err := intake.StoredFiles(ctx, l.files, l.bucket, l.account, id, text(row["envelope"]))
			messages[i] = byID(all)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	read := make(map[string]message, len(found))
	for i, row := range found {
		read[byPartition[text(row[rows.PK])]] = messages[i]
	}
	return read, nil
}

func byID(all []intake.NamedFile) message {
	m := make(message, len(all))
	for _, f := range all {
		m[f.ID] = f
	}
	return m
}

func inRow(row rows.Item) message {
	listed, _ := row["files"].(*types.AttributeValueMemberL)
	if listed == nil {
		return message{}
	}
	all := make([]intake.NamedFile, 0, len(listed.Value))
	for _, value := range listed.Value {
		f, _ := value.(*types.AttributeValueMemberM)
		if f == nil {
			continue
		}
		hash, _ := f.Value["hash"].(*types.AttributeValueMemberB)
		if hash == nil {
			continue
		}
		all = append(all, intake.NamedFile{Name: text(f.Value["name"]), File: intake.File{
			ID: text(f.Value["id"]), SHA256: hex.EncodeToString(hash.Value), MediaType: text(f.Value["mediaType"]),
		}})
	}
	return byID(all)
}

func text(value types.AttributeValue) string {
	if v, ok := value.(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}

func number(value types.AttributeValue) int64 {
	if v, ok := value.(*types.AttributeValueMemberN); ok {
		if n, err := strconv.ParseInt(v.Value, 10, 64); err == nil {
			return n
		}
	}
	return 0
}
