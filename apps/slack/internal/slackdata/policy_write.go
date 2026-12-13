package slackdata

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

// Retry only explicit transaction conflicts. Preserve the captured authority,
// conditions and idempotency token; never retry an uncertain commit here.
func writePolicySnapshot(ctx context.Context, client policyTransactionClient, request *dynamodb.TransactWriteItemsInput) (*dynamodb.TransactWriteItemsOutput, error) {
	var out *dynamodb.TransactWriteItemsOutput
	var err error
	for attempt := 0; attempt < policyTransactionAttempts; attempt++ {
		out, err = client.TransactWriteItems(ctx, request)
		if attempt == policyTransactionAttempts-1 || !policyTransactionConflict(err) {
			break
		}
		if err := waitPolicyConflictRetry(ctx, attempt); err != nil {
			return nil, err
		}
	}
	return out, err
}
