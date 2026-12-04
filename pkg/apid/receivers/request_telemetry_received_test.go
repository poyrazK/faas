package receivers

import (
	"testing"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/wire"
)

// The per-node received counter adds a row's requests once apid is done with
// it, and leaves out rows the gateway must resend or that apid never accepts.
func TestCountReceivedCountsFinishedRowsByNode(t *testing.T) {
	const node = "62946968-dbff-44fe-a7fd-6e02489826ad"
	ops := wire.NewOpsMetrics("rt_received_test")
	r := &requestTelemetryReceiver{ops: ops}
	for _, tc := range []struct {
		node    string
		count   int32
		outcome string
	}{
		{node, 30, RtOutcomeInserted},
		{node, 5, rtOutcomeNotRetained},
		{node, 2, rtOutcomeRateLimited},
		{node, 0, RtOutcomeInserted}, // an unset count is one request
		{node, 100, rtOutcomeAnalyticsBackpressure},
		{node, 100, rtOutcomeDBError},
		{node, 100, "invalid"},
		{"", 4, RtOutcomeInserted},
		{"not-a-uuid", 3, RtOutcomeInserted},
	} {
		r.countReceived(&apidpb.IncrementRequestTelemetryRequest{NodeId: tc.node, Count: tc.count},
			&apidpb.IncrementRequestTelemetryResponse{Outcome: tc.outcome})
	}
	got := map[string]float64{}
	families, err := ops.Registry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "rt_received_test_request_telemetry_received_requests_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "node_id" {
					got[label.GetValue()] += metric.GetCounter().GetValue()
				}
			}
		}
	}
	want := map[string]float64{node: 38, "unknown": 4, "invalid": 3}
	if len(got) != len(want) {
		t.Fatalf("received requests by node = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("received requests by node = %v, want %v", got, want)
		}
	}
}
