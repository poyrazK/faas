package debugcompare

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// PromotionCaptureTiming requires two complete, uninterrupted windows of
// verified full traffic. A canary's split minutes are outside both windows.
func PromotionCaptureTiming(p api.ReleasePerformancePromotion, now time.Time, retentionDays int) (string, time.Time) {
	targetEnd := nextCompleteMinute(p.PromotedAt.UTC()).Add(AutomaticWindow)
	ready := targetEnd.Add(api.RequestAnalyticsSettleLag)
	if p.FullTrafficEndedAt != nil && p.FullTrafficEndedAt.Before(targetEnd) {
		return api.ReleasePerformanceCaptureInterrupted, ready
	}
	if p.RolloutStartedAt == nil || p.BaselineFullStartedAt == nil {
		return api.ReleasePerformanceCaptureBaselineUnavailable, ready
	}
	baselineStart := p.RolloutStartedAt.UTC().Truncate(time.Minute).Add(-AutomaticWindow)
	switch {
	case p.BaselineFullStartedAt.After(baselineStart):
		return api.ReleasePerformanceCaptureBaselineUnavailable, ready
	case retentionDays <= 0:
		return api.ReleasePerformanceCaptureUnavailable, ready
	case baselineStart.Before(now.Add(-time.Duration(retentionDays) * 24 * time.Hour)):
		return api.ReleasePerformanceCaptureExpired, ready
	case now.Before(ready):
		return api.ReleasePerformanceCaptureWaiting, ready
	default:
		return api.ReleasePerformanceCapturePending, ready
	}
}

func BuildPromotionSnapshot(ctx context.Context, appID string, p api.ReleasePerformancePromotion, now time.Time, retentionDays int, fetch Fetch, coverage SnapshotCoverage) (api.ReleasePerformanceSnapshotSummary, []byte, error) {
	var summary api.ReleasePerformanceSnapshotSummary
	status, ready := PromotionCaptureTiming(p, now, retentionDays)
	if status != api.ReleasePerformanceCapturePending {
		return summary, nil, errors.New("promotion performance windows are unavailable")
	}
	app, err := uuid.Parse(appID)
	if err != nil {
		return summary, nil, err
	}
	id, err := uuid.Parse(p.ID)
	if err != nil || id == uuid.Nil {
		return summary, nil, errors.New("automatic promotion capture requires a recorded promotion ID")
	}
	comparison, sourceWindow, mirrorWindow, problem := selection(ctx, appID, api.DebugCompareRequest{
		Source: p.BaselineDeploymentID, Mirror: p.TargetDeploymentID, Since: AutomaticWindow.String(),
		BeforeAfter: &api.DebugCompareBeforeAfterRequest{
			BaselineUntil: p.RolloutStartedAt.UTC().Truncate(time.Minute).Format(time.RFC3339Nano),
			TargetUntil:   ready.Add(-api.RequestAnalyticsSettleLag).Format(time.RFC3339Nano),
		},
	}, retentionDays, now, nil)
	if problem != nil {
		return summary, nil, errors.New(problem.Detail)
	}
	comparison.BeforeAfter.Source = "recorded_promotion"
	comparison.BeforeAfter.CutoverAt = p.PromotedAt.UTC().Format(time.RFC3339Nano)
	evidence, evidenceStatus, err := buildAutomaticEvidence(ctx, comparison, sourceWindow, mirrorWindow, fetch, coverage)
	if err != nil {
		return summary, nil, err
	}
	return api.ReleasePerformanceSnapshotSummary{
		ID:                   uuid.NewSHA1(app, []byte("gregale.automatic-promotion.v1:"+id.String())).String(),
		BaselineDeploymentID: comparison.Source, TargetDeploymentID: comparison.Mirror, ObservedAt: now.UTC(),
		CaptureSource: api.ReleasePerformanceCapturePromotion, EvidenceStatus: evidenceStatus, PromotionID: id.String(),
	}, evidence, nil
}
