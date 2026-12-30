package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/jarrod-lowe/jmail-core/internal/addresses"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/files"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/tries"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/ingest"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/ingest/limits"
)

// others has the made-up accounts, each with the one that a call for it must not reach.
var others = map[string]string{madeup.Account: madeup.OtherAccount, madeup.OtherAccount: madeup.Account}

// The files of the check, in the folder of an account. No message has an ID like the folder's name.
const (
	checkFile    = madeup.CheckFile       // each account's check adds it, so that the other's has a file to try to read
	checkAttempt = "limits-check/attempt" // it is there only if a limit has failed
)

// CheckAccountLimits answers PUT /sys/v1/checks/accounts/{acct}/limits. With the credentials that any call for the
// account gets, it does what they are for, and tries to reach with them what they must not. Only this function has
// such credentials, so a test from outside can't try it. It never says anything of what it read.
func (h *Handler) CheckAccountLimits(
	ctx context.Context, request api.CheckAccountLimitsRequest, caller limits.Limits,
) (api.CheckAccountLimitsReply, error) {
	own := request.Acct
	other, ok := others[own]
	if !ok {
		return noSuchAccount(), nil
	}
	oneAccount, err := caller.OneAccount(ctx)
	if err != nil {
		return nil, err
	}
	storedFiles, err := caller.StoredFiles(ctx)
	if err != nil {
		return nil, err
	}
	directory, err := caller.Directory(ctx)
	if err != nil {
		return nil, err
	}
	table, adder := dynamodb.NewFromConfig(oneAccount), s3.NewFromConfig(oneAccount)
	reader, owners := s3.NewFromConfig(storedFiles), dynamodb.NewFromConfig(directory)

	_, ownRows := rows.ReadSettings(ctx, table, h.table, own)
	if errors.Is(ownRows, rows.ErrNoSettings) {
		return noSuchAccount(), nil // as in prod, where nothing may be added
	}
	somebody := []addresses.Address{{Kind: madeup.AddressKind, Value: madeup.Address}}
	_, addressOwner := addresses.Owner(ctx, owners, h.table, somebody)
	_, otherRows := rows.ReadSettings(ctx, table, h.table, other)
	_, directoryRows := addresses.Owner(ctx, table, h.table, somebody)
	_, rowsByDirectory := rows.ReadSettings(ctx, owners, h.table, own)
	_, otherFilesListed := reader.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: &h.bucket, Prefix: aws.String(files.OfAccount(other)), MaxKeys: aws.Int32(1),
	})

	outcome := func(try string, err error) api.Outcome { return api.Outcome(tries.Outcome(ctx, try, err)) }
	return api.CheckAccountLimits200{Body: api.AccountLimitChecks{
		OwnRows:          outcome("ownRows", ownRows),
		OwnFileAdded:     outcome("ownFileAdded", h.add(ctx, adder, files.OfAccount(own)+checkFile)),
		OwnFileRead:      outcome("ownFileRead", h.read(ctx, reader, files.OfAccount(own)+checkFile)),
		AddressOwner:     outcome("addressOwner", addressOwner),
		OtherRows:        outcome("otherRows", otherRows),
		OtherFileAdded:   outcome("otherFileAdded", h.add(ctx, adder, files.OfAccount(other)+checkAttempt)),
		OtherFileRead:    outcome("otherFileRead", h.read(ctx, reader, files.OfAccount(other)+checkFile)),
		OtherFilesListed: outcome("otherFilesListed", otherFilesListed),
		Directory:        outcome("directory", directoryRows),
		RowsByDirectory:  outcome("rowsByDirectory", rowsByDirectory),
	}}, nil
}

func noSuchAccount() api.CheckAccountLimits404 {
	return api.CheckAccountLimits404{Body: api.Error{Error: api.ErrorError{Kind: api.ErrorErrorKindNotFound}}}
}

// add adds a small file, unless it is there already. S3 says that only to those who may add it.
func (h *Handler) add(ctx context.Context, client *s3.Client, name string) error {
	data := []byte("made up")
	hash := sha256.Sum256(data)
	_, err := client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &h.bucket, Key: &name, Body: bytes.NewReader(data), IfNoneMatch: aws.String("*"),
		ContentType: aws.String("text/plain"), ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(hash[:])),
	})
	if answer, ok := errors.AsType[smithy.APIError](err); ok && answer.ErrorCode() == "PreconditionFailed" {
		return nil
	}
	return err
}

func (h *Handler) read(ctx context.Context, client *s3.Client, name string) error {
	object, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: &h.bucket, Key: &name})
	if err != nil {
		return err
	}
	return object.Body.Close()
}
