package githubd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/githubdgrpc"
)

// A push whose own files apid refuses (here the secret scan) is answered once:
// the delivery completes instead of retrying, and the commit gets a failed
// check naming the finding, since no deployment exists to write one.
func TestHandlePushRequest_DurableDeliveryReportsSourceRejection(t *testing.T) {
	scan := happyScan()
	_, svc, rec, checks := pushRig(t, &scan, nil)
	rejection := status.Error(codes.InvalidArgument, "EnqueueBuild: secret scan: Secret-shaped values found in uploaded source: crates/x/src/lib.rs:8354 (private_key_block); move detected secrets to `gregale secrets set`")
	rec.err = fmt.Errorf("apid enqueuer: EnqueueBuild: %w", rejection)
	body := []byte(`{"ref":"refs/heads/main","after":"sha-1","repository":{"full_name":"octo/api","name":"api"},"pusher":{"name":"alice"}}`)
	ctx := context.WithValue(context.Background(), webhookDeliveryContextKey{}, "delivery-1")

	if _, err := svc.HandlePushRequest(ctx, body); err != nil {
		t.Fatalf("HandlePushRequest error = %v, want a completed delivery (a retry gets the same answer)", err)
	}
	if len(rec.calls) != 1 {
		t.Fatalf("enqueue calls = %d, want 1", len(rec.calls))
	}
	if len(*checks) != 1 {
		t.Fatalf("checks = %+v, want one failed check", *checks)
	}
	got := (*checks)[0]
	if got.phase != githubdgrpc.CheckPhaseFailed || !strings.HasPrefix(got.summary, "Not deployed (scope: ") ||
		!strings.Contains(got.summary, "secret scan: Secret-shaped values found in uploaded source: crates/x/src/lib.rs:8354 (private_key_block)") ||
		strings.Contains(got.summary, "EnqueueBuild:") {
		t.Fatalf("check = %+v, want a failed check naming the finding", got)
	}
}

// Other enqueue failures still fail the delivery so the inbox retries them.
func TestHandlePushRequest_DurableDeliveryRetriesNonSourceRejections(t *testing.T) {
	for name, enqueueErr := range map[string]error{
		"unavailable":           status.Error(codes.Unavailable, "EnqueueBuild: secret scan: scanner down"),
		"githubd staging":       status.Error(codes.InvalidArgument, "EnqueueBuild: source_bytes must be > 0 (got 0)"),
		"plain transport error": errors.New("queue unavailable"),
	} {
		t.Run(name, func(t *testing.T) {
			scan := happyScan()
			_, svc, rec, checks := pushRig(t, &scan, nil)
			rec.err = enqueueErr
			body := []byte(`{"ref":"refs/heads/main","after":"sha-1","repository":{"full_name":"octo/api","name":"api"},"pusher":{"name":"alice"}}`)
			ctx := context.WithValue(context.Background(), webhookDeliveryContextKey{}, "delivery-1")
			if _, err := svc.HandlePushRequest(ctx, body); err == nil || !strings.Contains(err.Error(), "delivery-1 incomplete") {
				t.Fatalf("HandlePushRequest error = %v, want durable delivery retry error", err)
			}
			for _, c := range *checks {
				if c.phase == githubdgrpc.CheckPhaseFailed {
					t.Fatalf("checks = %+v, want no failed check before the retries run out", *checks)
				}
			}
		})
	}
}
