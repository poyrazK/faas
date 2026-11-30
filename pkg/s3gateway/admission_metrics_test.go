package s3gateway

import (
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestUploadSlotTimeoutIsObservable(t *testing.T) {
	reg := prometheus.NewRegistry()
	h := &Handler{putSlots: make(chan struct{}, 1), metrics: newGatewayAdmissionMetrics(reg)}
	if !h.acquirePutSlotWithin(t.Context(), "first", time.Millisecond) {
		t.Fatal("first request did not acquire a slot")
	}
	if h.acquirePutSlotWithin(t.Context(), "second", time.Millisecond) {
		t.Fatal("second request acquired a full slot")
	}
	h.releasePutSlot("first")
	if err := testutil.GatherAndCompare(reg, strings.NewReader(`
# HELP s3_gateway_slow_down_total Gateway-issued SlowDown responses by admission reason.
# TYPE s3_gateway_slow_down_total counter
s3_gateway_slow_down_total{reason="bucket_busy"} 0
s3_gateway_slow_down_total{reason="bucket_transition"} 0
s3_gateway_slow_down_total{reason="request_rate"} 0
s3_gateway_slow_down_total{reason="spool_capacity"} 0
s3_gateway_slow_down_total{reason="upload_slots"} 1
`), "s3_gateway_slow_down_total"); err != nil {
		t.Fatal(err)
	}
}
