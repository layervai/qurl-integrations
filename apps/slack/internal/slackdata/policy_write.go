package slackdata

import (
	"context"
	"math/rand/v2"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

// Retry only explicit transaction conflicts. Preserve the captured authority,
// conditions and idempotency token; never retry an uncertain commit here.
func writePolicySnapshot(ctx context.Context, client policyTransactionClient, request *dynamodb.TransactWriteItemsInput) (*dynamodb.TransactWriteItemsOutput, error) {
	var out *dynamodb.TransactWriteItemsOutput
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		out, err = client.TransactWriteItems(ctx, request)
		if attempt == 2 || !policyTransactionConflict(err) {
			break
		}
		//nolint:gosec // Jitter schedules retries; it is not an authentication value.
		timer := time.NewTimer(time.Duration(10+rand.IntN(11)) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return out, err
}
