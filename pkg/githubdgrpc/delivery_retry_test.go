package githubdgrpc

import (
	"errors"
	"fmt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"testing"
	"time"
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
