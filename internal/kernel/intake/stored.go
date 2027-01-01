package intake

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/files"
)

// NamedFile is one of a message's files, with the name that a person knows it by, if it has one.
type NamedFile struct {
	File
	Name string
}

// StoredFiles gives all the files of a message, less its content.json, from the envelope that was stored with it. The
// message's own row has only the first of them. The name is the one that the row has for the envelope.
func StoredFiles(ctx context.Context, client *s3.Client, bucket, account, message, name string) ([]NamedFile, error) {
	kept, err := readKept(ctx, client, bucket, account, message, name)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]keptFile, len(kept.Files))
	for _, f := range kept.Files {
		byID[f.ID] = f
	}
	var found []NamedFile
	for _, f := range kept.Envelope.Files { // which content.json isn't among
		if known, ok := byID[f.ID]; ok {
			found = append(found, NamedFile{File(known), f.Name})
		}
	}
	return found, nil
}

// StoredEnvelope gives the type of a message and the envelope that was stored with it, whose lists are whole. The message's
// own row has only the start of a long one. The name is the one that the row has for the envelope.
func StoredEnvelope(ctx context.Context, client *s3.Client, bucket, account, message, name string) (string, contract.Envelope, error) {
	kept, err := readKept(ctx, client, bucket, account, message, name)
	return kept.Type, kept.Envelope, err
}

func readKept(ctx context.Context, client *s3.Client, bucket, account, message, name string) (keptEnvelope, error) {
	key := files.OfMessage(account, message) + name
	object, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &key})
	if err != nil {
		return keptEnvelope{}, files.Error("read a stored envelope", err)
	}
	defer func() { _ = object.Body.Close() }()
	data, err := io.ReadAll(object.Body)
	if err != nil {
		return keptEnvelope{}, files.Error("read a stored envelope", err)
	}
	var kept keptEnvelope
	if err := json.Unmarshal(data, &kept); err != nil {
		return keptEnvelope{}, errors.New("a stored envelope can't be read") // the cause could have a value in it
	}
	return kept, nil
}
