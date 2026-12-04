package debugcompare

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func verifiedSnapshotCoverage(context.Context, time.Time, time.Time) (bool, error) {
	return true, nil
}

func TestAutomaticCaptureTiming(t *testing.T) {
	handoff := time.Date(2026, 12, 1, 13, 0, 6, 0, time.UTC)
	ready := time.Date(2026, 12, 1, 13, 33, 0, 0, time.UTC)
	expires := handoff.Truncate(time.Minute).Add(3*24*time.Hour - AutomaticWindow)
	for _, tc := range []struct {
		name string
		now  time.Time
		days int
		want string
	}{
		{"crossing minute still settling", ready.Add(-time.Nanosecond), 3, api.ReleasePerformanceCaptureWaiting},
		{"last minute settled", ready, 3, api.ReleasePerformanceCapturePending},
		{"entire window retained", expires, 3, api.ReleasePerformanceCapturePending},
		{"baseline start expired", expires.Add(time.Nanosecond), 3, api.ReleasePerformanceCaptureExpired},
		{"telemetry unavailable", ready, 0, api.ReleasePerformanceCaptureUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := AutomaticCaptureTiming(handoff, tc.now, tc.days)
			if got.Status != tc.want || !got.ReadyAt.Equal(ready) || !got.HandoffAt.Equal(handoff) {
				t.Fatalf("unexpected capture timing: %+v", got)
			}
		})
	}
	boundary := handoff.Truncate(time.Minute)
	got := AutomaticCaptureTiming(boundary, ready, 3)
	if !got.ReadyAt.Equal(ready.Add(-time.Minute)) {
		t.Fatalf("a minute-aligned handoff should keep the first minute: %+v", got)
	}
}

func TestBuildAutomaticSnapshotKeepsExactWindowsAndIdentity(t *testing.T) {
	const app = "d1000000-0000-0000-0000-000000000001"
	const baseline = "d2000000-0000-0000-0000-000000000001"
	const target = "d2000000-0000-0000-0000-000000000002"
	handoff := time.Date(2026, 12, 1, 13, 0, 6, 0, time.UTC)
	ready := time.Date(2026, 12, 1, 13, 33, 0, 0, time.UTC)
	targetSamples := api.RouteHealthMinLatencyRequests - 1
	reads := 0
	fetch := func(_ context.Context, id string, start, end time.Time, route string) (map[string]Stats, error) {
		reads++
		var expectedStart time.Time
		count := api.RouteHealthMinLatencyRequests
		switch id {
		case baseline:
			expectedStart = time.Date(2026, 12, 1, 12, 30, 0, 0, time.UTC)
		case target:
			expectedStart = time.Date(2026, 12, 1, 13, 1, 0, 0, time.UTC)
			count = targetSamples
		default:
			t.Fatalf("unexpected comparison deployment %s", id)
		}
		if !start.Equal(expectedStart) || !end.Equal(expectedStart.Add(30*time.Minute)) || route != "" {
			t.Fatalf("unexpected %s comparison window: %s to %s (%q)", id, start, end, route)
		}
		return map[string]Stats{
			"/checkout":           {P95: 150, N: count, ServerErrors: 2, SlowRequests: 3},
			"__route_other__":     {P95: 900, N: 200},
			"GET __route_other__": {P95: 900, N: 200},
		}, nil
	}
	ctx := context.Background()
	if _, _, err := BuildAutomaticSnapshot(ctx, app, baseline, target, handoff, ready.Add(-time.Second), 3, fetch, verifiedSnapshotCoverage); err == nil || reads != 0 {
		t.Fatalf("unsettled snapshot read telemetry: %v, %d reads", err, reads)
	}
	sparse, encoded, err := BuildAutomaticSnapshot(ctx, app, baseline, target, handoff, ready, 3, fetch, verifiedSnapshotCoverage)
	if err != nil || reads != 2 || sparse.EvidenceStatus != api.ReleasePerformanceEvidenceInsufficient {
		t.Fatalf("unexpected insufficient snapshot: %+v, %v, %d reads", sparse, err, reads)
	}
	var evidence api.ReleasePerformanceSnapshotEvidence
	if err := json.Unmarshal(encoded, &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence.MinimumRequests != api.RouteHealthMinLatencyRequests || evidence.Comparison.BeforeAfter.CutoverAt != handoff.Format(time.RFC3339Nano) ||
		len(evidence.Comparison.Routes) != 1 || evidence.Comparison.Routes[0].Route != "/checkout" || evidence.Comparison.Routes[0].MirrorN != targetSamples {
		t.Fatalf("missing original capture evidence: %+v", evidence)
	}
	targetSamples++
	qualified, _, err := BuildAutomaticSnapshot(ctx, app, baseline, target, handoff, ready.Add(time.Minute), 3, fetch, verifiedSnapshotCoverage)
	if err != nil || qualified.ID == "" || qualified.ID != sparse.ID || qualified.CaptureSource != api.ReleasePerformanceCaptureAutomatic || qualified.EvidenceStatus != api.ReleasePerformanceEvidenceAvailable {
		t.Fatalf("retry changed the identity or returned unexpected evidence: %+v, %v", qualified, err)
	}
	if _, _, err := BuildAutomaticSnapshot(ctx, app, baseline, target, handoff, handoff.Add(3*24*time.Hour), 3, fetch, verifiedSnapshotCoverage); err == nil || reads != 4 {
		t.Fatalf("expired snapshot read telemetry: %v, %d total reads", err, reads)
	}
}

func TestAutomaticSnapshotChecksBothWindowsBeforeReadingMetrics(t *testing.T) {
	const app = "d1000000-0000-0000-0000-000000000001"
	const baseline = "d2000000-0000-0000-0000-000000000001"
	const target = "d2000000-0000-0000-0000-000000000002"
	handoff := time.Date(2026, 12, 1, 13, 0, 6, 0, time.UTC)
	now := handoff.Add(time.Hour)
	starts := []time.Time{handoff.Truncate(time.Minute).Add(-AutomaticWindow), nextCompleteMinute(handoff)}
	waiting := errors.New("telemetry coverage pending")
	for _, tc := range []struct {
		name            string
		complete        bool
		baselineMissing bool
		baselinePending bool
		targetErr       error
		wantErr         error
		wantChecks      int
	}{
		{name: "both windows covered", complete: true, wantChecks: 2},
		{name: "known target gap", wantChecks: 2},
		{name: "target coverage is pending", targetErr: waiting, wantErr: waiting, wantChecks: 2},
		{name: "baseline insufficiency settles a pending target", baselineMissing: true, targetErr: waiting, wantChecks: 1},
		{name: "target insufficiency settles a pending baseline", baselinePending: true, wantChecks: 2},
		{name: "baseline coverage is pending", baselinePending: true, complete: true, wantErr: waiting, wantChecks: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checks := 0
			fetch := func(context.Context, string, time.Time, time.Time, string) (map[string]Stats, error) {
				if checks != 2 || !tc.complete || tc.wantErr != nil {
					t.Fatal("read metrics before verifying both windows")
				}
				return map[string]Stats{"GET /checkout": {N: 200, P95: 100}}, nil
			}
			coverage := func(_ context.Context, from, until time.Time) (bool, error) {
				if checks >= len(starts) || !from.Equal(starts[checks]) || !until.Equal(from.Add(AutomaticWindow)) {
					t.Fatalf("checked unexpected window [%s, %s)", from, until)
				}
				checks++
				if checks == 2 {
					return tc.complete, tc.targetErr
				}
				if tc.baselinePending {
					return false, waiting
				}
				return !tc.baselineMissing, nil
			}
			summary, encoded, err := BuildAutomaticSnapshot(t.Context(), app, baseline, target, handoff, now, 3, fetch, coverage)
			if checks != tc.wantChecks || !errors.Is(err, tc.wantErr) {
				t.Fatalf("coverage checks = %d, error = %v", checks, err)
			}
			if tc.wantErr != nil {
				if summary.ID != "" || len(encoded) != 0 {
					t.Fatalf("pending coverage produced a snapshot: %+v", summary)
				}
				return
			}
			var evidence api.ReleasePerformanceSnapshotEvidence
			if err := json.Unmarshal(encoded, &evidence); err != nil {
				t.Fatal(err)
			}
			if tc.complete {
				if summary.EvidenceStatus != api.ReleasePerformanceEvidenceAvailable || len(evidence.Comparison.Routes) != 1 {
					t.Fatalf("verified windows should retain route metrics: %+v, %+v", summary, evidence)
				}
				return
			}
			if summary.EvidenceStatus != api.ReleasePerformanceEvidenceInsufficient ||
				evidence.Comparison.BeforeAfter == nil || len(evidence.Comparison.Routes) != 0 {
				t.Fatalf("incomplete window should retain bounds without metrics: %+v, %+v", summary, evidence)
			}
		})
	}
}

func TestAutomaticRolloutSnapshotUsesCompleteStageMinutesAndStableID(t *testing.T) {
	const app = "d1000000-0000-0000-0000-000000000001"
	const baseline = "d2000000-0000-0000-0000-000000000001"
	const target = "d2000000-0000-0000-0000-000000000002"
	started := time.Date(2026, 12, 1, 10, 0, 12, 0, time.UTC)
	ended := time.Date(2026, 12, 1, 10, 5, 10, 0, time.UTC)
	ready := ended.Truncate(time.Minute).Add(api.RequestAnalyticsSettleLag)
	stage := api.DebugCompareRolloutStage{
		ID: "d3000000-0000-0000-0000-000000000001", Step: 2, TargetTrafficPercent: 10, StartedAt: started,
	}
	if status, _ := AutomaticRolloutCaptureTiming(stage, ready, 3); status != api.ReleasePerformanceCaptureInProgress {
		t.Fatalf("open stage capture status = %s", status)
	}
	stage.EndedAt = &ended
	if status, at := AutomaticRolloutCaptureTiming(stage, ready.Add(-time.Nanosecond), 3); status != api.ReleasePerformanceCaptureWaiting || !at.Equal(ready) {
		t.Fatalf("waiting capture status = %s, ready at %v", status, at)
	}
	if status, _ := AutomaticRolloutCaptureTiming(stage, ready, 0); status != api.ReleasePerformanceCaptureUnavailable {
		t.Fatalf("retention disabled status = %s", status)
	}
	if status, _ := AutomaticRolloutCaptureTiming(stage, started.Truncate(time.Minute).Add(3*24*time.Hour+time.Minute+time.Nanosecond), 3); status != api.ReleasePerformanceCaptureExpired {
		t.Fatalf("partially expired window status = %s", status)
	}

	reads := 0
	first := started.Truncate(time.Minute).Add(time.Minute)
	last := ended.Truncate(time.Minute)
	fetch := func(_ context.Context, id string, from, until time.Time, _ string) (map[string]Stats, error) {
		if (reads%2 == 0 && id != baseline) || (reads%2 != 0 && id != target) || !from.Equal(first) || !until.Equal(last) {
			t.Fatalf("read wrong release or window: %s %s %s", id, from, until)
		}
		reads++
		return map[string]Stats{
			"/checkout":       {P95: 130, N: 45, ServerErrors: 3, SlowRequests: 7},
			"__route_other__": {P95: 900, N: 200},
		}, nil
	}
	checks := 0
	coverage := func(_ context.Context, from, until time.Time) (bool, error) {
		if !from.Equal(first) || !until.Equal(last) {
			t.Fatalf("checked wrong rollout window: %s %s", from, until)
		}
		checks++
		return true, nil
	}
	ctx := context.Background()
	if _, _, err := BuildAutomaticRolloutSnapshot(ctx, app, baseline, target, stage, ready.Add(-time.Second), 3, fetch, coverage); err == nil || reads != 0 || checks != 0 {
		t.Fatalf("unsettled stage read telemetry: %v (%d reads)", err, reads)
	}
	snapshot, encoded, err := BuildAutomaticRolloutSnapshot(ctx, app, baseline, target, stage, ready, 3, fetch, coverage)
	if err != nil || checks != 1 || snapshot.RolloutStageID != stage.ID || snapshot.CaptureSource != api.ReleasePerformanceCaptureRolloutStage || snapshot.EvidenceStatus != api.ReleasePerformanceEvidenceInsufficient {
		t.Fatalf("unexpected stage snapshot: %+v, %v", snapshot, err)
	}
	var evidence api.ReleasePerformanceSnapshotEvidence
	if err := json.Unmarshal(encoded, &evidence); err != nil {
		t.Fatal(err)
	}
	view := evidence.Comparison.RolloutStage
	if view.Status != api.DebugRolloutInsufficientSamples || view.Window.Start != first.Format(time.RFC3339Nano) || view.Window.End != last.Format(time.RFC3339Nano) ||
		len(evidence.Comparison.Routes) != 1 || evidence.Comparison.Routes[0].MirrorN != 45 {
		t.Fatalf("capture lost stage bounds or counts: %+v", evidence)
	}
	retry, _, err := BuildAutomaticRolloutSnapshot(ctx, app, baseline, target, stage, ready.Add(time.Minute), 3, fetch, coverage)
	if err != nil || retry.ID != snapshot.ID {
		t.Fatalf("retry ID changed: %+v, %v", retry, err)
	}
	stage.ID = "d3000000-0000-0000-0000-000000000002"
	repeated, _, err := BuildAutomaticRolloutSnapshot(ctx, app, baseline, target, stage, ready.Add(time.Minute), 3, fetch, coverage)
	if err != nil || repeated.ID == snapshot.ID || reads != 6 {
		t.Fatalf("repeated step failed to get its own snapshot: %+v, %v", repeated, err)
	}
}

func TestAutomaticRolloutSnapshotRecordsStageWithoutCompleteMinute(t *testing.T) {
	started := time.Date(2026, 12, 1, 10, 0, 40, 0, time.UTC)
	ended := started.Add(20 * time.Second)
	stage := api.DebugCompareRolloutStage{
		ID: "d3000000-0000-0000-0000-000000000001", Step: 1, TargetTrafficPercent: 5, StartedAt: started, EndedAt: &ended,
	}
	snapshot, encoded, err := BuildAutomaticRolloutSnapshot(context.Background(),
		"d1000000-0000-0000-0000-000000000001", "d2000000-0000-0000-0000-000000000001", "d2000000-0000-0000-0000-000000000002",
		stage, ended.Add(api.RouteHealthIngestionLag), 3, func(context.Context, string, time.Time, time.Time, string) (map[string]Stats, error) {
			t.Fatal("short stage attempted to read telemetry")
			return nil, nil
		}, func(context.Context, time.Time, time.Time) (bool, error) {
			t.Fatal("short stage attempted to check telemetry")
			return false, nil
		})
	if err != nil || snapshot.EvidenceStatus != api.ReleasePerformanceEvidenceNoCompleteMinutes {
		t.Fatalf("unexpected short stage result: %+v, %v", snapshot, err)
	}
	var evidence api.ReleasePerformanceSnapshotEvidence
	if err := json.Unmarshal(encoded, &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence.Comparison.RolloutStage.Window != nil || len(evidence.Comparison.Routes) != 0 || evidence.Comparison.RolloutStage.Stage.ID != stage.ID {
		t.Fatalf("short stage has fake telemetry or an incorrect receipt: %+v", evidence)
	}
}
