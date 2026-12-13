package slackdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func TestWritePolicySnapshotConflictRetry(t *testing.T) {
	conflict := func(codes ...string) error {
		reasons := make([]ddbtypes.CancellationReason, len(codes))
		for i, code := range codes {
			reasons[i].Code = aws.String(code)
		}
		return &ddbtypes.TransactionCanceledException{CancellationReasons: reasons}
	}
	for _, tc := range []struct {
		name     string
		failure  error
		recover  bool
		failures int
		cancel   bool
		calls    int
	}{
		{name: "workspace conflict then success", failure: conflict("TransactionConflict", "None"), recover: true, calls: 2},
		{name: "policy conflict then success", failure: conflict("None", "TransactionConflict"), recover: true, calls: 2},
		{name: "burst clears after old budget", failure: conflict("TransactionConflict", "None"), recover: true, failures: 4, calls: 5},
		{name: "both conflict exhaustion", failure: conflict("TransactionConflict", "TransactionConflict"), calls: 6},
		{name: "condition and conflict", failure: conflict("ConditionalCheckFailed", "TransactionConflict"), calls: 1},
		{name: "throttle and conflict", failure: conflict("TransactionConflict", "ThrottlingError"), calls: 1},
		{name: "unknown reason", failure: conflict("TransactionConflict", ""), calls: 1},
		{name: "wrong reason count", failure: conflict("TransactionConflict"), calls: 1},
		{name: "uncertain transport", failure: errors.New("connection lost"), calls: 1},
		{name: "cancel during backoff", failure: conflict("None", "TransactionConflict"), cancel: true, calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			request := &dynamodb.TransactWriteItemsInput{
				ClientRequestToken: aws.String("original-request"),
				TransactItems: []ddbtypes.TransactWriteItem{{ConditionCheck: &ddbtypes.ConditionCheck{
					TableName: aws.String("workspace"), ConditionExpression: aws.String("policy_generation = :original"),
					ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{":original": stringAttr("captured-generation")},
				}}},
			}
			before, err := json.Marshal(request)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			client := &policyTestDDB{transact: func(in *dynamodb.TransactWriteItemsInput) error {
				calls++
				after, marshalErr := json.Marshal(in)
				if marshalErr != nil || !bytes.Equal(before, after) {
					t.Fatal("retry changed captured authority or request token")
				}
				if tc.cancel {
					cancel()
				}
				if tc.recover && calls > max(1, tc.failures) {
					return nil
				}
				return tc.failure
			}}
			_, err = writePolicySnapshot(ctx, client, request)
			if calls != tc.calls {
				t.Fatalf("calls=%d, want %d", calls, tc.calls)
			}
			switch {
			case tc.cancel:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("error=%v", err)
				}
			case tc.recover:
				if err != nil {
					t.Fatal(err)
				}
			default:
				if !errors.Is(err, tc.failure) {
					t.Fatalf("failure changed: %v", err)
				}
			}
		})
	}
}

func TestPolicyConflictRetryStopsAtRevokedAuthority(t *testing.T) {
	calls := 0
	client := &policyTestDDB{transact: func(_ *dynamodb.TransactWriteItemsInput) error {
		calls++
		if calls == 1 {
			return &ddbtypes.TransactionCanceledException{CancellationReasons: []ddbtypes.CancellationReason{
				{Code: aws.String("None")}, {Code: aws.String("TransactionConflict")},
			}}
		}
		return &ddbtypes.TransactionCanceledException{CancellationReasons: []ddbtypes.CancellationReason{
			{Code: aws.String(policyConditionFailed)}, {Code: aws.String("None")},
		}}
	}}
	err := commitPolicyUpdate(context.Background(), client, &dynamodb.TransactWriteItemsInput{}, &PolicyAuthorization{})
	var changed *Error
	if calls != 2 || !errors.As(err, &changed) || changed.Code != ErrCodePolicyWorkspaceChanged {
		t.Fatalf("revoked authority retried or lost: calls=%d error=%v", calls, err)
	}
}
