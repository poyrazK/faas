package githubdgrpc

import (
	"errors"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

const admissionBusy = "delivery admission in progress"

// DeliveryInProgress distinguishes an active publication lease from an outage.
func DeliveryInProgress(remaining time.Duration) error {
	st := status.New(codes.Unavailable, admissionBusy)
	retry, err := st.WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(max(remaining, time.Second))})
	if err != nil {
		return st.Err()
	}
	return retry.Err()
}

// DeliveryRetryDelay waits for the last busy app in a webhook fan-out. Other
// Unavailable responses still count towards the normal retry budget.
func DeliveryRetryDelay(err error) time.Duration {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		var delay time.Duration
		for _, cause := range joined.Unwrap() {
			delay = max(delay, DeliveryRetryDelay(cause))
		}
		return delay
	}
	var rpc interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &rpc) {
		return 0
	}
	st := rpc.GRPCStatus()
	if st == nil || st.Code() != codes.Unavailable || st.Message() != admissionBusy {
		return 0
	}
	for _, detail := range st.Details() {
		if retry, ok := detail.(*errdetails.RetryInfo); ok {
			return retry.RetryDelay.AsDuration()
		}
	}
	return 0
}
