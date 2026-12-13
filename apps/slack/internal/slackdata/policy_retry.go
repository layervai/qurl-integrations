package slackdata

import (
	"context"
	"math/rand/v2"
	"time"
)

const policyTransactionAttempts = 6

// Same-workspace transactions can contend on the binding even across channels.
// Exponential jitter spreads a short burst without a process-local lock or
// refreshing the original authority. Five waits add at most 620 milliseconds.
func waitPolicyConflictRetry(ctx context.Context, attempt int) error {
	minimumMillis := 10 << attempt
	//nolint:gosec // Retry scheduling does not require cryptographic randomness.
	delay := time.Duration(minimumMillis+rand.IntN(minimumMillis+1)) * time.Millisecond
	timer := time.NewTimer(delay)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
