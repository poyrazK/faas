package gateway

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// Collapse quantizes LatencyMS to its bucket's upper bound; the folded row
// keeps the exact latency sum and maximum of the requests it stands for, so
// apid's request time and max latency are not one bucket high per request.
func TestCollapseKeepsExactLatencyOfFoldedRequests(t *testing.T) {
	account, app, dep := uuid.New(), uuid.New(), uuid.New()
	at := time.Date(2026, 11, 30, 12, 0, 5, 0, time.UTC)
	row := func(latency int) RequestTelemetryRow {
		return RequestTelemetryRow{AccountID: account, AppID: app, DeploymentID: dep, Route: "GET /rates",
			Method: "GET", Status: 200, LatencyMS: latency, ReceivedAt: at, Count: 1}
	}
	out := collapseRequestTelemetry([]RequestTelemetryRow{row(2), row(4), row(6), row(0)})
	if len(out) != 2 {
		t.Fatalf("collapsed into %d rows, want 2 (0 ms and the 10 ms bucket)", len(out))
	}
	var folded RequestTelemetryRow
	for _, r := range out {
		if r.LatencyMS == 10 {
			folded = r
		}
	}
	sum, most, ok := folded.ExactLatency()
	if folded.Count != 3 || !ok || sum != 12 || most != 6 {
		t.Fatalf("folded row: count %d, exact (%d, %d, %v); want 3, (12, 6, true)", folded.Count, sum, most, ok)
	}
	// A row already collapsed keeps its sum when collapsed again.
	again := collapseRequestTelemetry([]RequestTelemetryRow{folded, row(8)})
	if sum, most, ok := again[0].ExactLatency(); len(again) != 1 || again[0].Count != 4 || !ok || sum != 20 || most != 8 {
		t.Fatalf("recollapsed: %d rows, count %d, exact (%d, %d, %v); want 1, 4, (20, 8, true)", len(again), again[0].Count, sum, most, ok)
	}
}
