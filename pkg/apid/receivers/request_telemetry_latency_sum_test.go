package receivers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// A raw row keeps the exact latency sum its gateway sent, for route request
// time; a missing sum or one its bucket cannot hold is stored as NULL.
func TestRequestTelemetryReceiverStoresExactLatencySum(t *testing.T) {
	for _, tc := range []struct {
		name     string
		sum, max *int64
		want     int64
		valid    bool
		admitted int64
	}{
		{name: "exact sum and admission minute", sum: proto.Int64(12), max: proto.Int64(6), want: 12, valid: true, admitted: time.Minute.Milliseconds()},
		{name: "older gateway"},
		{name: "sum past the bucket", sum: proto.Int64(40), max: proto.Int64(10)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanPro}}
			r := NewRequestTelemetryReceiver(store, nil, nil, true)
			req := &apidpb.IncrementRequestTelemetryRequest{
				AccountId: uuid.NewString(), AppId: uuid.NewString(), DeploymentId: uuid.NewString(),
				RouteTemplate: "other", Method: "GET", HttpStatus: 200, LatencyMs: 10, Count: 3,
				ReceivedAtUnixMs: time.Minute.Milliseconds() + 1, AdmittedMinuteUnixMs: tc.admitted,
			}
			if tc.sum != nil {
				req.LatencySumMs, req.LatencyMaxMs = tc.sum, proto.Int32(int32(*tc.max))
			}
			out := r.HandleOne(context.Background(), req)
			if out.GetOutcome() != RtOutcomeInserted || len(store.inserted) != 1 {
				t.Fatalf("outcome %q, inserts %d", out.GetOutcome(), len(store.inserted))
			}
			if got := store.inserted[0].LatencySumMs; got.Valid != tc.valid || got.Int64 != tc.want {
				t.Fatalf("latency_sum_ms stored as %+v, want %d (valid %v)", got, tc.want, tc.valid)
			}
			if got := store.inserted[0].AdmittedMinute; got.Valid != (tc.admitted != 0) || (got.Valid && got.Time.UnixMilli() != tc.admitted) {
				t.Fatalf("admitted_minute stored as %+v, want %d", got, tc.admitted)
			}
		})
	}
}
