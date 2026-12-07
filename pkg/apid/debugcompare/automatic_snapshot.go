package debugcompare

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const AutomaticWindow = 30 * time.Minute

// SnapshotCoverage verifies raw delivery over an exact capture window.
// A false result without an error records insufficient evidence. An error
// defers capture unless the other window already establishes insufficiency.
type SnapshotCoverage func(ctx context.Context, from, until time.Time) (bool, error)

// AutomaticCaptureTiming waits for the full target window and its raw
// telemetry delivery cutoff.
func AutomaticCaptureTiming(handoff, now time.Time, retentionDays int) api.ReleasePerformanceCaptureStatus {
	handoff = handoff.UTC()
	ready := nextCompleteMinute(handoff).Add(AutomaticWindow + api.RequestAnalyticsSettleLag)
	out := api.ReleasePerformanceCaptureStatus{HandoffAt: &handoff, ReadyAt: &ready}
	switch {
	case retentionDays <= 0:
		out.Status = api.ReleasePerformanceCaptureUnavailable
	case handoff.Truncate(time.Minute).Add(-AutomaticWindow).Before(now.Add(-time.Duration(retentionDays) * 24 * time.Hour)):
		out.Status = api.ReleasePerformanceCaptureExpired
	case now.Before(ready):
		out.Status = api.ReleasePerformanceCaptureWaiting
	default:
		out.Status = api.ReleasePerformanceCapturePending
	}
	return out
}

// BuildAutomaticSnapshot records a full handoff with a deterministic identity
// based on its receipt, independent of later ingestion or worker retries.
func BuildAutomaticSnapshot(ctx context.Context, appID, baseline, target string, handoff, now time.Time, retentionDays int, fetch Fetch, coverage SnapshotCoverage) (api.ReleasePerformanceSnapshotSummary, []byte, error) {
	var summary api.ReleasePerformanceSnapshotSummary
	if AutomaticCaptureTiming(handoff, now, retentionDays).Status != api.ReleasePerformanceCapturePending {
		return summary, nil, errors.New("automatic performance capture window is not ready")
	}
	app, err := uuid.Parse(appID)
	if err != nil {
		return summary, nil, err
	}
	response, sourceWindow, mirrorWindow, problem := selection(ctx, appID, api.DebugCompareRequest{
		Source: baseline, Mirror: target, Since: AutomaticWindow.String(), BeforeAfter: &api.DebugCompareBeforeAfterRequest{},
	}, retentionDays, now, func(context.Context, string, string) (time.Time, *api.Problem) {
		return handoff, nil
	})
	if problem != nil {
		return summary, nil, errors.New(problem.Detail)
	}
	view := response.BeforeAfter
	if response.Source == response.Mirror || view == nil || view.BaselineWindow.RetentionClamped ||
		view.TargetWindow.RetentionClamped || view.TargetWindow.SettlingClamped {
		return summary, nil, errors.New("automatic performance capture requires full before and after windows")
	}
	evidence, status, err := buildAutomaticEvidence(ctx, response, sourceWindow, mirrorWindow, fetch, coverage)
	if err != nil {
		return summary, nil, err
	}
	identity := "gregale.automatic-handoff.v1:" + response.Mirror + ":" + view.CutoverAt
	return api.ReleasePerformanceSnapshotSummary{
		ID: uuid.NewSHA1(app, []byte(identity)).String(), BaselineDeploymentID: response.Source,
		TargetDeploymentID: response.Mirror, ObservedAt: now.UTC(),
		CaptureSource: api.ReleasePerformanceCaptureAutomatic, EvidenceStatus: status,
	}, evidence, nil
}

func automaticEvidenceStatus(comparison api.DebugCompareResponse) string {
	if hasComparableRoute(comparison.Routes, api.RouteHealthMinLatencyRequests) {
		return api.ReleasePerformanceEvidenceAvailable
	}
	return api.ReleasePerformanceEvidenceInsufficient
}

// AutomaticRolloutCaptureTiming waits for a closed stage and its last full
// telemetry minute. A short stage can still be recorded without a comparison.
func AutomaticRolloutCaptureTiming(stage api.DebugCompareRolloutStage, now time.Time, retentionDays int) (string, *time.Time) {
	if stage.EndedAt == nil {
		return api.ReleasePerformanceCaptureInProgress, nil
	}
	end := stage.EndedAt.UTC()
	lastMinute := end.Truncate(time.Minute)
	firstMinute := nextCompleteMinute(stage.StartedAt.UTC())
	ready := lastMinute.Add(api.RequestAnalyticsSettleLag)
	retainedFrom := now.Add(-time.Duration(retentionDays) * 24 * time.Hour)
	if !firstMinute.Before(lastMinute) {
		// There is no full minute to retain, so keep the closure eligible
		// for the same amount of time as recently closed stages.
		firstMinute = end
		ready = lastMinute.Add(api.RouteHealthIngestionLag)
	}
	if end.After(ready) {
		ready = end
	}
	switch {
	case retentionDays <= 0:
		return api.ReleasePerformanceCaptureUnavailable, &ready
	case firstMinute.Before(retainedFrom):
		return api.ReleasePerformanceCaptureExpired, &ready
	case now.Before(ready):
		return api.ReleasePerformanceCaptureWaiting, &ready
	default:
		return api.ReleasePerformanceCapturePending, &ready
	}
}

func BuildAutomaticRolloutSnapshot(ctx context.Context, appID, baseline, target string, stage api.DebugCompareRolloutStage, now time.Time, retentionDays int, fetch Fetch, coverage SnapshotCoverage) (api.ReleasePerformanceSnapshotSummary, []byte, error) {
	var summary api.ReleasePerformanceSnapshotSummary
	if status, _ := AutomaticRolloutCaptureTiming(stage, now, retentionDays); status != api.ReleasePerformanceCapturePending {
		return summary, nil, errors.New("automatic rollout stage capture is not ready")
	}
	app, err := uuid.Parse(appID)
	if err != nil {
		return summary, nil, err
	}
	stageID, err := uuid.Parse(stage.ID)
	if err != nil || stageID == uuid.Nil {
		return summary, nil, errors.New("automatic rollout stage capture requires a recorded stage ID")
	}
	response, window, problem := selectRollout(ctx, appID, api.DebugCompareRequest{
		Source: baseline, Mirror: target, RolloutStage: &api.DebugCompareRolloutStageRequest{ID: stageID.String()},
	}, retentionDays, now, func(context.Context, string, string, api.DebugCompareRolloutStageRequest) ([]api.DebugCompareRolloutStage, error) {
		return []api.DebugCompareRolloutStage{stage}, nil
	})
	if problem != nil {
		return summary, nil, errors.New(problem.Detail)
	}
	view := response.RolloutStage
	switch view.Status {
	case api.DebugRolloutAvailable, api.DebugRolloutNoCompleteMinutes:
	default:
		return summary, nil, errors.New("rollout stage evidence is unavailable")
	}
	if view.Window != nil && (view.Window.RetentionClamped || view.Window.SettlingClamped) {
		return summary, nil, errors.New("automatic rollout capture requires the full settled stage")
	}
	evidence, status, err := buildAutomaticEvidence(ctx, response, window, window, fetch, coverage)
	if err != nil {
		return summary, nil, err
	}
	return api.ReleasePerformanceSnapshotSummary{
		ID:                   uuid.NewSHA1(app, []byte("gregale.automatic-rollout-stage.v1:"+stageID.String())).String(),
		BaselineDeploymentID: response.Source, TargetDeploymentID: response.Mirror, ObservedAt: now.UTC(),
		CaptureSource: api.ReleasePerformanceCaptureRolloutStage, EvidenceStatus: status, RolloutStageID: stageID.String(),
	}, evidence, nil
}

func buildAutomaticEvidence(ctx context.Context, comparison api.DebugCompareResponse, sourceWindow, mirrorWindow bounds, fetch Fetch, coverage SnapshotCoverage) ([]byte, string, error) {
	status := api.ReleasePerformanceEvidenceNoCompleteMinutes
	if comparison.RolloutStage == nil || comparison.RolloutStage.Status != api.DebugRolloutNoCompleteMinutes {
		// Check delivery before reading statistics, so a backlog clearing
		// between the two cannot validate an earlier, incomplete read.
		complete, err := checkAutomaticSnapshotCoverage(ctx, sourceWindow, mirrorWindow, coverage)
		if err != nil {
			return nil, "", err
		}
		if complete {
			var problem *api.Problem
			comparison, problem = readStats(ctx, comparison, sourceWindow, mirrorWindow, fetch)
			if problem != nil {
				return nil, "", errors.New(problem.Detail)
			}
			comparison.Routes = namedComparisonRoutes(comparison.Routes)
		} else {
			comparison.Routes = []api.DebugCompareRouteStats{}
		}
		status = automaticEvidenceStatus(comparison)
		if comparison.RolloutStage != nil && status == api.ReleasePerformanceEvidenceInsufficient {
			comparison.RolloutStage.Status = api.DebugRolloutInsufficientSamples
		}
	}
	evidence, err := json.Marshal(api.ReleasePerformanceSnapshotEvidence{
		Comparison: comparison, TraceBreakdowns: []api.DebugCompareTraceBreakdown{},
		MinimumRequests: api.RouteHealthMinLatencyRequests,
	})
	if err != nil {
		return nil, "", err
	}
	if len(evidence) > SnapshotMaxEvidenceBytes {
		return nil, "", errors.New("the automatic performance snapshot exceeds the evidence size limit")
	}
	return evidence, status, nil
}

func checkAutomaticSnapshotCoverage(ctx context.Context, baseline, target bounds, coverage SnapshotCoverage) (bool, error) {
	if coverage == nil {
		return false, errors.New("automatic performance capture requires verifiable telemetry windows")
	}
	baselineComplete, baselineErr := coverage(ctx, baseline.start, baseline.end)
	if baseline == target || (baselineErr == nil && !baselineComplete) {
		return baselineComplete, baselineErr
	}
	targetComplete, targetErr := coverage(ctx, target.start, target.end)
	if targetErr == nil && !targetComplete {
		return false, nil
	}
	if baselineErr != nil {
		return false, baselineErr
	}
	return baselineComplete && targetComplete, targetErr
}
