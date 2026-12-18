package githubdgrpc

import (
	"errors"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	admissionBusy   = "delivery admission in progress"
	deployRateLimit = "DEPLOY_RATE_LIMITED"
)

// DeliveryInProgress distinguishes an active publication lease from an outage.
func DeliveryInProgress(remaining time.Duration) error {
	st := status.New(codes.Unavailable, admissionBusy)
	retry, err := st.WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(max(remaining, time.Second))})
	if err != nil {
		return st.Err()
	}
	return retry.Err()
}

// DeliveryRateLimited preserves the hourly reset across the RPC boundary.
// Other ResourceExhausted errors (for example a full queue) still spend retries.
func DeliveryRateLimited(message string, remaining time.Duration) error {
	st := status.New(codes.ResourceExhausted, message)
	retry, err := st.WithDetails(
		&errdetails.ErrorInfo{Domain: "gregale.dev", Reason: deployRateLimit},
		&errdetails.RetryInfo{RetryDelay: durationpb.New(max(remaining, time.Second))},
	)
	if err != nil {
		return st.Err()
	}
	return retry.Err()
}

// DeliveryRetryDelay waits for the last admission lease or deploy window
// in a webhook fan-out. Ordinary failures retain their finite retry budget.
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
	if st == nil {
		return 0
	}
	deferAdmission := st.Code() == codes.Unavailable && st.Message() == admissionBusy
	var delay time.Duration
	for _, detail := range st.Details() {
		switch d := detail.(type) {
		case *errdetails.ErrorInfo:
			if st.Code() == codes.ResourceExhausted && d.Domain == "gregale.dev" && d.Reason == deployRateLimit {
				deferAdmission = true
			}
		case *errdetails.RetryInfo:
			delay = d.RetryDelay.AsDuration()
		}
	}
	if deferAdmission {
		return delay
	}
	return 0
}
