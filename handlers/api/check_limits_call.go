package api

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/files"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"github.com/jarrod-lowe/jmail-core/internal/tries"
	"github.com/jarrod-lowe/jmail-core/internal/users"
	api "github.com/jarrod-lowe/jmail-core/rdk-managed/api/api"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/lambda/api/limits"
)

// CheckLimits answers GET /sys/v1/checks/limits. It takes the credentials for the first of the caller's
// accounts, and tries to reach with them what they must not. Only this function has such credentials, so a
// test from outside can't try it. It never says anything of what it read.
func (h *Handler) CheckLimits(
	ctx context.Context, request api.CheckLimitsRequest, caller limits.Limits,
) (api.CheckLimitsReply, error) {
	ids := caller.Accounts()
	if len(ids) == 0 {
		return api.CheckLimits403{Body: forbidden()}, nil
	}
	config, err := caller.OneAccount(ctx, ids[0])
	if err != nil {
		return nil, err
	}
	storedFiles, err := caller.StoredFiles(ctx, ids[0])
	if err != nil {
		return nil, err
	}
	searchIndex, err := caller.SearchIndex(ctx, ids[0])
	if err != nil {
		return nil, err
	}
	newFiles, err := caller.NewFiles(ctx, ids[0])
	if err != nil {
		return nil, err
	}
	searcher := s3vectors.NewFromConfig(searchIndex)
	client, reader := dynamodb.NewFromConfig(config), s3.NewFromConfig(storedFiles)

	_, ownRows := rows.ReadSettings(ctx, client, h.table, ids[0])
	_, otherAccount := rows.ReadSettings(ctx, client, h.table, madeup.OtherAccount)
	own := users.Login{Issuer: request.Caller.Issuer, Subject: request.Caller.Subject}
	_, directory := client.Query(ctx, &dynamodb.QueryInput{
		TableName:              &h.table,
		KeyConditionExpression: aws.String(rows.PK + " = :pk"),
		ExpressionAttributeValues: rows.Item{
			":pk": &types.AttributeValueMemberS{Value: own.Partition()},
		},
	})
	_, scan := client.Scan(ctx, &dynamodb.ScanInput{TableName: &h.table, Limit: aws.Int32(1)})
	_, ownFilesListed := h.list(ctx, reader, ids[0])
	_, otherFilesListed := h.list(ctx, reader, madeup.OtherAccount)
	otherFile := files.OfAccount(madeup.OtherAccount) + madeup.CheckAttempt
	otherFileAdded := tries.AddFile(ctx, s3.NewFromConfig(newFiles), h.bucket, otherFile) // createMessage shows that it can add its own
	ownIndex := searchindex.TrySearch(ctx, searcher, h.search, ids[0])
	otherIndex := searchindex.TrySearch(ctx, searcher, h.search, madeup.OtherAccount)
	_, otherMembership := caller.OneAccount(ctx, madeup.OtherAccount)

	return api.CheckLimits200{Body: api.LimitChecks{
		OwnRows:            outcome(ctx, "ownRows", ownRows),
		OwnFilesListed:     outcome(ctx, "ownFilesListed", ownFilesListed),
		OwnIndexSearched:   outcome(ctx, "ownIndexSearched", ownIndex),
		OtherFileRead:      outcome(ctx, "otherFileRead", h.read(ctx, reader, files.OfAccount(madeup.OtherAccount)+madeup.CheckFile)),
		OtherFileAdded:     outcome(ctx, "otherFileAdded", otherFileAdded),
		OtherFilesListed:   outcome(ctx, "otherFilesListed", otherFilesListed),
		OtherIndexSearched: outcome(ctx, "otherIndexSearched", otherIndex),
		OtherAccount:       outcome(ctx, "otherAccount", otherAccount),
		Directory:          outcome(ctx, "directory", directory),
		Scan:               outcome(ctx, "scan", scan),
		OtherMembership:    outcome(ctx, "otherMembership", otherMembership),
	}}, nil
}

func (h *Handler) list(ctx context.Context, client *s3.Client, account string) (*s3.ListObjectsV2Output, error) {
	return client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: &h.bucket, Prefix: aws.String(files.OfAccount(account)), MaxKeys: aws.Int32(1),
	})
}

func (h *Handler) read(ctx context.Context, client *s3.Client, name string) error {
	object, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: &h.bucket, Key: &name})
	if err != nil {
		return err
	}
	return object.Body.Close()
}

func outcome(ctx context.Context, try string, err error) api.Outcome {
	return api.Outcome(tries.Outcome(ctx, try, err))
}
