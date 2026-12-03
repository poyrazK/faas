package debugcompare

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPrepareSnapshotPreservesIssuedEvidenceAndDeduplicates(t *testing.T) {
	key := []byte("test-comparison-binding-key")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	comparison := snapshotFixture(now)
	comparison.SnapshotProof = SnapshotProof(key, comparison, now)
	trace := comparison
	trace.RouteFilter = "/checkout"
	trace.TraceBreakdown = &api.DebugCompareTraceBreakdown{Route: "/checkout", SlowRequestThresholdMS: 1000, SampleLimit: 20}
	trace.SnapshotProof = SnapshotProof(key, trace, now.Add(time.Second))
	request := api.SaveReleasePerformanceSnapshotRequest{Comparison: comparison, TraceComparisons: []api.DebugCompareResponse{trace}}

	first, evidence, err := PrepareSnapshot(key, comparison.AppID, request, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	retry, second, err := PrepareSnapshot(key, comparison.AppID, request, now.Add(30*24*time.Hour))
	if err != nil || first.ID == "" || retry.ID != first.ID || !first.ObservedAt.Equal(now) || !bytes.Equal(evidence, second) {
		t.Fatalf("replayed save = %+v, %v, first %+v", retry, err, first)
	}
	var out api.ReleasePerformanceSnapshotEvidence
	if err := json.Unmarshal(evidence, &out); err != nil {
		t.Fatal(err)
	}
	if out.Comparison.SnapshotProof != "" || out.Comparison.WindowStart != comparison.WindowStart ||
		out.Comparison.Routes[0].SourceP95 != 120 || len(out.TraceBreakdowns) != 1 ||
		out.TraceBreakdowns[0].Route != "/checkout" {
		t.Fatalf("saved evidence changed: %s", evidence)
	}
}

func TestPrepareSnapshotRejectsTamperingAndMismatchedTraceScope(t *testing.T) {
	key := []byte("test-comparison-binding-key")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, name := range []string{"modified stats", "other app", "other interval", "unexpected route", "duplicate route"} {
		t.Run(name, func(t *testing.T) {
			comparison := snapshotFixture(now)
			comparison.SnapshotProof = SnapshotProof(key, comparison, now)
			appID := comparison.AppID
			trace := comparison
			trace.RouteFilter = "/checkout"
			trace.TraceBreakdown = &api.DebugCompareTraceBreakdown{Route: "/checkout", SlowRequestThresholdMS: 1000}
			switch name {
			case "modified stats":
				comparison.Routes = []api.DebugCompareRouteStats{{Route: "/checkout", SourceP95: 0}}
			case "other app":
				appID = "00000000-0000-4000-8000-000000000020"
			case "other interval":
				trace.WindowStart = now.Add(-30 * time.Minute).Format(time.RFC3339Nano)
			case "unexpected route":
				trace.RouteFilter, trace.TraceBreakdown.Route = "/other", "/other"
			}
			trace.SnapshotProof = SnapshotProof(key, trace, now)
			req := api.SaveReleasePerformanceSnapshotRequest{Comparison: comparison, TraceComparisons: []api.DebugCompareResponse{trace}}
			if name == "duplicate route" {
				req.TraceComparisons = append(req.TraceComparisons, trace)
			}
			if _, _, err := PrepareSnapshot(key, appID, req, now); err == nil {
				t.Fatal("accepted invalid snapshot evidence")
			}
		})
	}
}

func snapshotFixture(now time.Time) api.DebugCompareResponse {
	return api.DebugCompareResponse{
		AppID:       "00000000-0000-4000-8000-000000000010",
		Source:      "00000000-0000-4000-8000-000000000041",
		Mirror:      "00000000-0000-4000-8000-000000000042",
		WindowStart: now.Add(-time.Hour).Format(time.RFC3339Nano), WindowEnd: now.Format(time.RFC3339Nano),
		SlowRequestThresholdMS: 1000,
		Routes:                 []api.DebugCompareRouteStats{{Route: "/checkout", SourceP95: 120}},
	}
}
