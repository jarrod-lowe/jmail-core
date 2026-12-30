package api

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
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
	client := dynamodb.NewFromConfig(config)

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
	_, otherMembership := caller.OneAccount(ctx, madeup.OtherAccount)

	return api.CheckLimits200{Body: api.LimitChecks{
		OwnRows:         outcome(ctx, "ownRows", ownRows),
		OtherAccount:    outcome(ctx, "otherAccount", otherAccount),
		Directory:       outcome(ctx, "directory", directory),
		Scan:            outcome(ctx, "scan", scan),
		OtherMembership: outcome(ctx, "otherMembership", otherMembership),
	}}, nil
}

func outcome(ctx context.Context, try string, err error) api.Outcome {
	return api.Outcome(tries.Outcome(ctx, try, err))
}
