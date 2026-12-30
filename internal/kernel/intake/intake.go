// Package intake takes in messages from their types. "Intake calls" in TYPE-CONTRACT.md describes it. It
// prepares a message, which gives it an ID and links to upload its files, and then commits it, which stores it.
//
// Its errors never hold the dedupe key, a link or anything else of a message, so they can be logged.
package intake

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	linksLast = 15 * time.Minute
	idLength  = 26 // 130 bits
)

// ErrNoAccount is the error when there is no such account.
var ErrNoAccount = errors.New("there is no such account")

// File is one that a type will upload. A row and a signed header hold what is in it, so check it first.
type File struct {
	ID        string
	Role      string
	Size      int64
	SHA256    string // in hex
	MediaType string
	Charset   string // empty if there is none, or the type doesn't know it
}

// contentType is what S3 stores, and gives whoever downloads the file.
func (f File) contentType() string {
	if f.Charset == "" {
		return f.MediaType
	}
	return f.MediaType + "; charset=" + f.Charset
}

// Upload is how to upload one file: a PUT with all of these headers.
type Upload struct {
	ID      string
	URL     string
	Headers map[string]string
}

// Prepared is where a message stands. If it exists, there is nothing to upload.
type Prepared struct {
	MessageID string
	Exists    bool
	ExpiresAt time.Time
	Uploads   []Upload
}

// Intake takes in the messages of one account.
type Intake struct {
	table, bucket, account string
	credentials            aws.CredentialsProvider
	dynamo                 *dynamodb.Client
	files                  *s3.Client
	links                  *s3.PresignClient
	now                    func() time.Time
}

// New makes an Intake. The config's credentials are what limit it to the account.
func New(config aws.Config, table, bucket, account string) *Intake {
	files := s3.NewFromConfig(config)
	return &Intake{
		table: table, bucket: bucket, account: account, credentials: config.Credentials,
		dynamo: dynamodb.NewFromConfig(config), files: files, links: s3.NewPresignClient(files), now: time.Now,
	}
}

// MessageID is the ID of the message that a type gives this key in this account. It must stay as it is for good, or
// every message would be stored again. Each part has its length before it, so that no two messages are hashed alike.
func MessageID(account, kind, dedupeKey string) string {
	hash := sha256.New()
	for _, part := range []string{account, kind, dedupeKey} {
		_, _ = fmt.Fprintf(hash, "%d:%s", len(part), part) // it never fails
	}
	return strings.ToLower(base32.StdEncoding.EncodeToString(hash.Sum(nil)))[:idLength]
}

// fileName is a file's name in the bucket. It has the whole hash: a type takes an upload that is refused, because the
// name is taken, for a success. With part of the hash, a sender could make two files with one name.
func (i *Intake) fileName(message string, f File) string {
	return i.folder(message) + f.ID + "-" + f.SHA256
}

// folder is what the names of all a message's files start with.
func (i *Intake) folder(message string) string { return "mail/" + i.account + "/" + message + "/" }

// Prepare gives the message its ID, notes which files were promised, and signs a link for each. A repeat is harmless.
// If the message is stored already, it only says so.
func (i *Intake) Prepare(ctx context.Context, kind, dedupeKey string, files []File) (Prepared, error) {
	prepared := Prepared{MessageID: MessageID(i.account, kind, dedupeKey)}
	stored, err := i.stored(ctx, prepared.MessageID)
	if err != nil {
		return Prepared{}, err
	}
	if prepared.Exists = stored != nil; prepared.Exists {
		return prepared, nil
	}
	now := i.now()
	row, err := prepRow(i.account, prepared.MessageID, now, files)
	if err != nil {
		return Prepared{}, err
	}
	// Before the links, so that no file can be there that no row tells of.
	if _, err := i.dynamo.PutItem(ctx, &dynamodb.PutItemInput{TableName: &i.table, Item: row}); err != nil {
		return Prepared{}, fmt.Errorf("write which files were promised: %w", err)
	}
	if prepared.ExpiresAt, err = i.expiry(ctx, now); err != nil {
		return Prepared{}, err
	}
	for _, f := range files {
		upload, err := i.upload(ctx, prepared.MessageID, f)
		if err != nil {
			return Prepared{}, err
		}
		prepared.Uploads = append(prepared.Uploads, upload)
	}
	return prepared, nil
}

// stored gives the message's row, or nil if there is none, and fails with ErrNoAccount if the account isn't there. The
// row has only its key and what says how it was delivered.
func (i *Intake) stored(ctx context.Context, message string) (rows.Item, error) {
	reply, err := i.dynamo.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{RequestItems: map[string]types.KeysAndAttributes{
		i.table: {
			Keys:                 []rows.Item{rows.SettingsKey(i.account), rows.MessageKey(i.account, message)},
			ConsistentRead:       aws.Bool(true),
			ProjectionExpression: aws.String("#pk, #thread, #deliveries"),
			ExpressionAttributeNames: map[string]string{
				"#pk": rows.PK, "#thread": threadID, "#deliveries": deliveryIDs,
			},
		},
	}})
	if err != nil {
		return nil, fmt.Errorf("read the account and the message: %w", err)
	}
	if len(reply.UnprocessedKeys) > 0 {
		return nil, errors.New("DynamoDB didn't read both the account and the message") // the type tries again
	}
	found := map[string]rows.Item{}
	for _, item := range reply.Responses[i.table] {
		found[text(item[rows.PK])] = item
	}
	if found[rows.StatePartition(i.account)] == nil {
		return nil, ErrNoAccount
	}
	return found[rows.MessagePartition(i.account, message)], nil
}

// prepRow is the row that says which files were promised for a message.
func prepRow(account, message string, at time.Time, files []File) (rows.Item, error) {
	list := make([]types.AttributeValue, 0, len(files))
	for _, f := range files {
		hash, err := hex.DecodeString(f.SHA256)
		if err != nil {
			return nil, errors.New("the hash of a file isn't hex")
		}
		promised := rows.Item{
			"id": rows.Text(f.ID), "role": rows.Text(f.Role), "mediaType": rows.Text(f.MediaType),
			"size": rows.Number(f.Size), "hash": &types.AttributeValueMemberB{Value: hash},
		}
		if f.Charset != "" {
			promised["charset"] = rows.Text(f.Charset)
		}
		list = append(list, &types.AttributeValueMemberM{Value: promised})
	}
	item := rows.PrepKey(account, message)
	item["at"] = rows.Number(at.Unix())
	item[rows.Rev] = rows.Text(rand.Text()) // so that a commit can tell if the list has changed
	item["files"] = &types.AttributeValueMemberL{Value: list}
	return item, nil
}

// expiry is when links that are signed from now on stop working. They die with the credentials that sign them.
func (i *Intake) expiry(ctx context.Context, now time.Time) (time.Time, error) {
	credentials, err := i.credentials.Retrieve(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("get the credentials that sign links: %w", err)
	}
	expiry := now.Add(linksLast)
	if credentials.CanExpire && credentials.Expires.Before(expiry) {
		expiry = credentials.Expires
	}
	return expiry.UTC().Truncate(time.Second), nil
}

// upload signs a link that takes exactly this file, and never replaces one.
func (i *Intake) upload(ctx context.Context, message string, f File) (Upload, error) {
	hash, err := hex.DecodeString(f.SHA256)
	if err != nil {
		return Upload{}, errors.New("the hash of a file isn't hex")
	}
	link, err := i.links.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket: &i.bucket, Key: aws.String(i.fileName(message, f)),
		ContentLength: &f.Size, ContentType: aws.String(f.contentType()), IfNoneMatch: aws.String("*"),
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(hash)),
	}, s3.WithPresignExpires(linksLast))
	if err != nil {
		return Upload{}, errors.New("sign a link to upload a file") // the cause could have the file's name
	}
	// The SDK leaves these two out for an empty file. Its hash still holds the upload to that.
	headers := map[string]string{"Content-Length": strconv.FormatInt(f.Size, 10), "Content-Type": f.contentType()}
	for name, values := range link.SignedHeader {
		if name != "Host" { // which goes with the link
			headers[name] = strings.Join(values, ",")
		}
	}
	return Upload{ID: f.ID, URL: link.URL, Headers: headers}, nil
}
