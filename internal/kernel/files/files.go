// Package files knows what the files of messages are called in the bucket, and reads content.json. "Names in files" in
// DATA-MODEL.md lists the names.
//
// Its errors never have a file's name in them, so they can be logged.
package files

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/jarrod-lowe/jmail-core/contract"
)

// MaxZipped is more than gzip can make of the largest content.json, however badly it does.
const MaxZipped = contract.MaxContentBytes + 100_000

// ErrNotContent is the error for a file that isn't gzipped, or is too long for a content.json.
var ErrNotContent = errors.New("the file isn't a gzipped content.json")

// OfAccount is what the names of all an account's files start with.
func OfAccount(account string) string { return "mail/" + account + "/" }

// OfMessage is what the names of all a message's files start with.
func OfMessage(account, message string) string { return OfAccount(account) + message + "/" }

// Name is a file's name. It has the whole hash, in hex: a type takes an upload that is refused, because the name is
// taken, for a success. With part of the hash, a sender could make two files with one name.
func Name(account, message, id, hash string) string {
	return OfMessage(account, message) + id + "-" + hash
}

// ReadContent gives what a content.json has in it, unzipped. It doesn't check it any further.
func ReadContent(ctx context.Context, client *s3.Client, bucket, name string) ([]byte, error) {
	object, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &name})
	if err != nil {
		return nil, Error("read content.json", err)
	}
	defer func() { _ = object.Body.Close() }()
	// All of it first, so that a broken connection isn't taken for a broken file.
	zipped, err := io.ReadAll(io.LimitReader(object.Body, MaxZipped+1))
	if err != nil {
		return nil, Error("read content.json", err)
	}
	unzip, err := gzip.NewReader(bytes.NewReader(zipped))
	if err != nil {
		return nil, ErrNotContent
	}
	content, err := io.ReadAll(io.LimitReader(unzip, contract.MaxContentBytes+1))
	if err != nil || len(content) > contract.MaxContentBytes {
		return nil, ErrNotContent
	}
	return content, nil
}

// LinksEnd is when links that are signed from now on, to last so long, stop working. They die with the credentials that
// sign them.
func LinksEnd(ctx context.Context, signer aws.CredentialsProvider, now time.Time, last time.Duration) (time.Time, error) {
	credentials, err := signer.Retrieve(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("get the credentials that sign links: %w", err)
	}
	end := now.Add(last)
	if credentials.CanExpire && credentials.Expires.Before(end) {
		end = credentials.Expires
	}
	return end.UTC().Truncate(time.Second), nil
}

// Code is what S3 calls an error, or nothing if it didn't answer.
func Code(err error) string {
	if refused, ok := errors.AsType[smithy.APIError](err); ok {
		return refused.ErrorCode()
	}
	return ""
}

// Error leaves out the text of an error of S3's, which can have a file's name in it.
func Error(doing string, err error) error {
	if code := Code(err); code != "" {
		return fmt.Errorf("%s: S3 answered %s", doing, code)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s: there was no time left", doing)
	}
	return fmt.Errorf("%s: S3 didn't answer", doing)
}
