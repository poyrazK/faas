package debugcompare

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPrepareSnapshotPreservesIssuedEvidenceAndDeduplicates(t *testing.T) {
	key := []byte("test-comparison-binding-key")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	comparison := snapshotFixture(now)
	comparison.SnapshotProof = SnapshotProof(key, comparison, now, false)
	trace := comparison
	trace.RouteFilter = "/checkout"
	trace.TraceBreakdown = &api.DebugCompareTraceBreakdown{Route: "/checkout", SlowRequestThresholdMS: 1000, SampleLimit: 20}
	trace.SnapshotProof = SnapshotProof(key, trace, now.Add(time.Second), false)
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

func TestPrepareSnapshotRequiresSettledNamedRouteEvidence(t *testing.T) {
	key := []byte("test-comparison-binding-key")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	named := api.DebugCompareRouteStats{Route: "GET /checkout", SourceN: 120, MirrorN: 120, SourceP95: 120, MirrorP95: 130}
	overflow := api.DebugCompareRouteStats{Route: "GET __route_other__", SourceN: 200, MirrorN: 200}
	var unverifiedID string
	for _, tc := range []struct {
		name    string
		routes  []api.DebugCompareRouteStats
		settled bool
		want    string
	}{
		{name: "unverified delivery", routes: []api.DebugCompareRouteStats{named}, want: api.ReleasePerformanceEvidenceInsufficient},
		{name: "verified delivery", routes: []api.DebugCompareRouteStats{named}, settled: true, want: api.ReleasePerformanceEvidenceAvailable},
		{name: "empty comparison", settled: true, want: api.ReleasePerformanceEvidenceInsufficient},
		{name: "overflow only", routes: []api.DebugCompareRouteStats{overflow}, settled: true, want: api.ReleasePerformanceEvidenceInsufficient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			comparison := snapshotFixture(now.Add(-time.Hour))
			comparison.Routes = tc.routes
			comparison.SnapshotProof = SnapshotProof(key, comparison, now, tc.settled)
			req := api.SaveReleasePerformanceSnapshotRequest{Comparison: comparison}
			saved, _, err := PrepareSnapshot(key, comparison.AppID, req, now.Add(time.Hour))
			if err != nil || saved.EvidenceStatus != tc.want {
				t.Fatalf("saved comparison = %+v, %v", saved, err)
			}
			if !tc.settled {
				unverifiedID = saved.ID
			}
			if tc.want == api.ReleasePerformanceEvidenceAvailable && saved.ID == unverifiedID {
				t.Fatal("verified observation reused the unverified snapshot")
			}
		})
	}
}

func TestPrepareSnapshotRejectsTamperingAndMismatchedTraceScope(t *testing.T) {
	key := []byte("test-comparison-binding-key")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, name := range []string{"modified stats", "modified coverage", "other app", "other interval", "unexpected route", "duplicate route"} {
		t.Run(name, func(t *testing.T) {
			comparison := snapshotFixture(now)
			comparison.SnapshotProof = SnapshotProof(key, comparison, now, false)
			appID := comparison.AppID
			trace := comparison
			trace.RouteFilter = "/checkout"
			trace.TraceBreakdown = &api.DebugCompareTraceBreakdown{Route: "/checkout", SlowRequestThresholdMS: 1000}
			switch name {
			case "modified stats":
				comparison.Routes = []api.DebugCompareRouteStats{{Route: "/checkout", SourceP95: 0}}
			case "modified coverage":
				comparison.SnapshotProof = strings.Replace(comparison.SnapshotProof, ".", snapshotSettledSuffix+".", 1)
			case "other app":
				appID = "00000000-0000-4000-8000-000000000020"
			case "other interval":
				trace.WindowStart = now.Add(-30 * time.Minute).Format(time.RFC3339Nano)
			case "unexpected route":
				trace.RouteFilter, trace.TraceBreakdown.Route = "/other", "/other"
			}
			trace.SnapshotProof = SnapshotProof(key, trace, now, false)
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

func TestPrepareSnapshotRequiresMatchingTraceSlowCounts(t *testing.T) {
	key := []byte("test-comparison-binding-key")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	baselineSlow, targetSlow := int64(10), int64(12)
	comparison := snapshotFixture(now.Add(-time.Hour))
	comparison.Routes[0].SourceSlowRequests = &baselineSlow
	comparison.Routes[0].MirrorSlowRequests = &targetSlow
	comparison.Routes[0].SourceN, comparison.Routes[0].MirrorN = 120, 120
	comparison.SnapshotProof = SnapshotProof(key, comparison, now, true)

	for _, tc := range []struct {
		name             string
		baseline, target int64
		wantError        bool
	}{
		{name: "matching counts", baseline: baselineSlow, target: targetSlow},
		{name: "older baseline count", baseline: 1, target: targetSlow, wantError: true},
		{name: "older target count", baseline: baselineSlow, target: 2, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := comparison
			trace.RouteFilter = "/checkout"
			trace.TraceBreakdown = &api.DebugCompareTraceBreakdown{
				Route: trace.RouteFilter, SlowRequestThresholdMS: 1000,
				Baseline: api.DebugCompareTraceCoverage{RetainedSlowRequests: tc.baseline},
				Target:   api.DebugCompareTraceCoverage{RetainedSlowRequests: tc.target},
			}
			trace.SnapshotProof = SnapshotProof(key, trace, now.Add(-time.Minute), false)
			req := api.SaveReleasePerformanceSnapshotRequest{Comparison: comparison, TraceComparisons: []api.DebugCompareResponse{trace}}
			saved, raw, err := PrepareSnapshot(key, comparison.AppID, req, now)
			if tc.wantError {
				if err == nil || !strings.Contains(err.Error(), "slow-request counts differ") {
					t.Fatalf("stale trace breakdown was accepted or rejected for the wrong reason: %v", err)
				}
				return
			}
			if err != nil || saved.EvidenceStatus != api.ReleasePerformanceEvidenceAvailable {
				t.Fatalf("coherent snapshot should be available: %+v, %v", saved, err)
			}
			var evidence api.ReleasePerformanceSnapshotEvidence
			if err := json.Unmarshal(raw, &evidence); err != nil || len(evidence.TraceBreakdowns) != 1 {
				t.Fatalf("coherent trace was not retained: %s, %v", raw, err)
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
