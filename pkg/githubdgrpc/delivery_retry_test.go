package githubdgrpc

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestDeliveryRetryDelay(t *testing.T) {
	unavailable := status.Error(codes.Unavailable, "ordinary failure")
	if DeliveryRetryDelay(unavailable) != 0 {
		t.Fatal("ordinary outage bypassed the attempt limit")
	}
	wire := status.FromProto(status.Convert(DeliveryInProgress(9 * time.Minute)).Proto()).Err()
	err := fmt.Errorf("fan-out: %w", errors.Join(unavailable, DeliveryInProgress(time.Minute), fmt.Errorf("app: %w", wire)))
	if got := DeliveryRetryDelay(err); got != 9*time.Minute {
		t.Fatalf("retry after %v", got)
	}
}

func TestDeliveryRetryDelayQuotaWindow(t *testing.T) {
	quota := DeliveryRateLimited("hourly deploys exhausted", 47*time.Minute)
	wire := status.FromProto(status.Convert(quota).Proto()).Err()
	err := fmt.Errorf("partial push: %w", errors.Join(DeliveryInProgress(time.Minute), fmt.Errorf("app: %w", wire)))
	if got := DeliveryRetryDelay(err); got != 47*time.Minute {
		t.Fatalf("retry after %v, want the quota reset", got)
	}
	other, err := status.New(codes.ResourceExhausted, "full queue").WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(time.Minute)})
	if err != nil || DeliveryRetryDelay(other.Err()) != 0 {
		t.Fatalf("unrelated failure escaped the retry budget: %v, %v", other, err)
	}
	if got := DeliveryRetryDelay(DeliveryRateLimited("reset", -time.Second)); got != time.Second {
		t.Fatalf("overdue reset should retry promptly, got %v", got)
	}
}
