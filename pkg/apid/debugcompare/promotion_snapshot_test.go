package debugcompare

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func promotionFixture() api.ReleasePerformancePromotion {
	started := time.Date(2026, 12, 1, 10, 0, 17, 0, time.UTC)
	stable := started.Truncate(time.Minute).Add(-time.Hour)
	return api.ReleasePerformancePromotion{
		ID: "d1000000-0000-0000-0000-000000000001", BaselineDeploymentID: "d2000000-0000-0000-0000-000000000001",
		TargetDeploymentID: "d2000000-0000-0000-0000-000000000002", RolloutStartedAt: &started,
		BaselineFullStartedAt: &stable, PromotedAt: started.Add(time.Hour),
	}
}

func TestPromotionCaptureTimingRequiresContinuousRoutingEvidence(t *testing.T) {
	p := promotionFixture()
	ready := p.PromotedAt.Truncate(time.Minute).Add(time.Minute + AutomaticWindow + api.RequestAnalyticsSettleLag)
	status, actual := PromotionCaptureTiming(p, ready.Add(-time.Nanosecond), 3)
	if status != api.ReleasePerformanceCaptureWaiting || !actual.Equal(ready) {
		t.Fatalf("waiting promotion = %s, %v", status, actual)
	}
	targetEnds := ready.Add(-api.RequestAnalyticsSettleLag)
	p.FullTrafficEndedAt = &targetEnds
	if status, _ := PromotionCaptureTiming(p, ready, 3); status != api.ReleasePerformanceCapturePending {
		t.Fatalf("a window ending exactly at traffic change is complete: %s", status)
	}
	targetEnds = targetEnds.Add(-time.Nanosecond)
	if status, _ := PromotionCaptureTiming(p, ready, 3); status != api.ReleasePerformanceCaptureInterrupted {
		t.Fatalf("interrupted promotion = %s", status)
	}
	p.FullTrafficEndedAt = nil
	if status, _ := PromotionCaptureTiming(p, ready.Add(3*24*time.Hour), 3); status != api.ReleasePerformanceCaptureExpired {
		t.Fatalf("expired baseline = %s", status)
	}
	stable := p.RolloutStartedAt.Truncate(time.Minute).Add(-AutomaticWindow + time.Nanosecond)
	p.BaselineFullStartedAt = &stable
	if status, _ := PromotionCaptureTiming(p, ready, 3); status != api.ReleasePerformanceCaptureBaselineUnavailable {
		t.Fatalf("partially verified baseline = %s", status)
	}
	p.BaselineFullStartedAt = nil
	if status, _ := PromotionCaptureTiming(p, ready, 3); status != api.ReleasePerformanceCaptureBaselineUnavailable {
		t.Fatalf("unverified baseline = %s", status)
	}
}

func TestPromotionSnapshotKeepsTwoFullTrafficWindowsAndIdentity(t *testing.T) {
	p := promotionFixture()
	const app = "d3000000-0000-0000-0000-000000000001"
	_, ready := PromotionCaptureTiming(p, p.PromotedAt, 3)
	beforeEnd := p.RolloutStartedAt.Truncate(time.Minute)
	afterEnd := ready.Add(-api.RequestAnalyticsSettleLag)
	reads := 0
	fetch := func(_ context.Context, id string, start, end time.Time, _ string) (map[string]Stats, error) {
		want := beforeEnd
		if id == p.TargetDeploymentID {
			want = afterEnd
		} else if id != p.BaselineDeploymentID {
			t.Fatalf("unexpected deployment %s", id)
		}
		if !end.Equal(want) || !start.Equal(want.Add(-AutomaticWindow)) {
			t.Fatalf("unexpected window for %s: %s to %s", id, start, end)
		}
		reads++
		return map[string]Stats{"/checkout": {P95: 170, N: 101}}, nil
	}
	ctx := context.Background()
	summary, raw, err := BuildPromotionSnapshot(ctx, app, p, ready, 3, fetch, verifiedSnapshotCoverage)
	if err != nil || reads != 2 || summary.CaptureSource != api.ReleasePerformanceCapturePromotion || summary.PromotionID != p.ID || summary.EvidenceStatus != api.ReleasePerformanceEvidenceAvailable {
		t.Fatalf("unexpected snapshot: %+v, %v", summary, err)
	}
	var evidence api.ReleasePerformanceSnapshotEvidence
	if err := json.Unmarshal(raw, &evidence); err != nil {
		t.Fatal(err)
	}
	if view := evidence.Comparison.BeforeAfter; view.Source != "recorded_promotion" || view.CutoverAt != p.PromotedAt.Format(time.RFC3339Nano) || view.BaselineWindow.End != beforeEnd.Format(time.RFC3339Nano) {
		t.Fatalf("incorrect stored promotion evidence: %+v", view)
	}
	retry, _, err := BuildPromotionSnapshot(ctx, app, p, ready.Add(time.Minute), 3, fetch, verifiedSnapshotCoverage)
	if err != nil || summary.ID != retry.ID {
		t.Fatalf("retry changed snapshot identity: %+v, %v", retry, err)
	}
	p.ID = "d1000000-0000-0000-0000-000000000002"
	second, _, err := BuildPromotionSnapshot(ctx, app, p, ready, 3, fetch, verifiedSnapshotCoverage)
	if err != nil || summary.ID == second.ID {
		t.Fatalf("separate promotion reused snapshot identity: %+v, %v", second, err)
	}
}
