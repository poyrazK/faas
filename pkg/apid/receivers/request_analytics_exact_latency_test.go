package receivers

import (
	"testing"

	"google.golang.org/protobuf/proto"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
)

// apid takes a row's exact latency only when a gateway sent it and a
// collapse of count requests in the row's bucket could produce it.
func TestExactRowLatency(t *testing.T) {
	for _, tc := range []struct {
		name     string
		sum      *int64
		most     *int32
		upper    int32
		count    int
		wantSum  int64
		wantMost int
		wantOK   bool
	}{
		{name: "sent", sum: proto.Int64(12), most: proto.Int32(6), upper: 10, count: 3, wantSum: 12, wantMost: 6, wantOK: true},
		{name: "all zero ms", sum: proto.Int64(0), most: proto.Int32(0), upper: 0, count: 5, wantOK: true},
		{name: "older gateway", upper: 10, count: 3},
		{name: "max above bucket", sum: proto.Int64(12), most: proto.Int32(11), upper: 10, count: 3},
		{name: "sum above count times max", sum: proto.Int64(19), most: proto.Int32(6), upper: 10, count: 3},
		{name: "negative", sum: proto.Int64(-1), most: proto.Int32(6), upper: 10, count: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &apidpb.IncrementRequestTelemetryRequest{LatencyMs: tc.upper, LatencySumMs: tc.sum, LatencyMaxMs: tc.most}
			sum, most, ok := exactRowLatency(req, tc.count)
			if sum != tc.wantSum || most != tc.wantMost || ok != tc.wantOK {
				t.Fatalf("exactRowLatency = (%d, %d, %v); want (%d, %d, %v)", sum, most, ok, tc.wantSum, tc.wantMost, tc.wantOK)
			}
		})
	}
}
