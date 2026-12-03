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

// AutomaticCaptureTiming uses the same complete-minute boundary and ingestion
// lag as a recorded cutover comparison. A partial window is never captured.
func AutomaticCaptureTiming(handoff, now time.Time, retentionDays int) api.ReleasePerformanceCaptureStatus {
	handoff = handoff.UTC()
	ready := nextCompleteMinute(handoff).Add(AutomaticWindow + api.RouteHealthIngestionLag)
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
func BuildAutomaticSnapshot(ctx context.Context, appID, baseline, target string, handoff, now time.Time, retentionDays int, fetch Fetch) (api.ReleasePerformanceSnapshotSummary, []byte, error) {
	var summary api.ReleasePerformanceSnapshotSummary
	if AutomaticCaptureTiming(handoff, now, retentionDays).Status != api.ReleasePerformanceCapturePending {
		return summary, nil, errors.New("automatic performance capture window is not ready")
	}
	app, err := uuid.Parse(appID)
	if err != nil {
		return summary, nil, err
	}
	response, problem := Build(ctx, appID, api.DebugCompareRequest{
		Source: baseline, Mirror: target, Since: AutomaticWindow.String(), BeforeAfter: &api.DebugCompareBeforeAfterRequest{},
	}, retentionDays, now, fetch, func(context.Context, string, string) (time.Time, *api.Problem) {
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
	evidence, err := encodeAutomaticSnapshot(response)
	if err != nil {
		return summary, nil, err
	}
	identity := "gregale.automatic-handoff.v1:" + response.Mirror + ":" + view.CutoverAt
	return api.ReleasePerformanceSnapshotSummary{
		ID: uuid.NewSHA1(app, []byte(identity)).String(), BaselineDeploymentID: response.Source,
		TargetDeploymentID: response.Mirror, ObservedAt: now.UTC(),
		CaptureSource: api.ReleasePerformanceCaptureAutomatic, EvidenceStatus: automaticEvidenceStatus(response),
	}, evidence, nil
}

func automaticEvidenceStatus(comparison api.DebugCompareResponse) string {
	for _, route := range comparison.Routes {
		if route.SourceN >= api.RouteHealthMinLatencyRequests && route.MirrorN >= api.RouteHealthMinLatencyRequests {
			return api.ReleasePerformanceEvidenceAvailable
		}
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
	ready := lastMinute.Add(api.RouteHealthIngestionLag)
	if end.After(ready) {
		ready = end
	}
	retainedFrom := now.Add(-time.Duration(retentionDays) * 24 * time.Hour)
	if !firstMinute.Before(lastMinute) {
		// There is no full minute to retain, so keep the closure eligible
		// for the same amount of time as recently closed stages.
		firstMinute = end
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

func BuildAutomaticRolloutSnapshot(ctx context.Context, appID, baseline, target string, stage api.DebugCompareRolloutStage, now time.Time, retentionDays int, fetch Fetch) (api.ReleasePerformanceSnapshotSummary, []byte, error) {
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
	response, problem := BuildRollout(ctx, appID, api.DebugCompareRequest{
		Source: baseline, Mirror: target, RolloutStage: &api.DebugCompareRolloutStageRequest{ID: stageID.String()},
	}, retentionDays, now, fetch, func(context.Context, string, string, api.DebugCompareRolloutStageRequest) ([]api.DebugCompareRolloutStage, error) {
		return []api.DebugCompareRolloutStage{stage}, nil
	})
	if problem != nil {
		return summary, nil, errors.New(problem.Detail)
	}
	view := response.RolloutStage
	var evidenceStatus string
	switch view.Status {
	case api.DebugRolloutAvailable:
		evidenceStatus = api.ReleasePerformanceEvidenceAvailable
	case api.DebugRolloutInsufficientSamples:
		evidenceStatus = api.ReleasePerformanceEvidenceInsufficient
	case api.DebugRolloutNoCompleteMinutes:
		evidenceStatus = api.ReleasePerformanceEvidenceNoCompleteMinutes
	default:
		return summary, nil, errors.New("rollout stage evidence is unavailable")
	}
	if view.Window != nil && (view.Window.RetentionClamped || view.Window.SettlingClamped) {
		return summary, nil, errors.New("automatic rollout capture requires the full settled stage")
	}
	evidence, err := encodeAutomaticSnapshot(response)
	if err != nil {
		return summary, nil, err
	}
	return api.ReleasePerformanceSnapshotSummary{
		ID:                   uuid.NewSHA1(app, []byte("gregale.automatic-rollout-stage.v1:"+stageID.String())).String(),
		BaselineDeploymentID: response.Source, TargetDeploymentID: response.Mirror, ObservedAt: now.UTC(),
		CaptureSource: api.ReleasePerformanceCaptureRolloutStage, EvidenceStatus: evidenceStatus, RolloutStageID: stageID.String(),
	}, evidence, nil
}

func encodeAutomaticSnapshot(comparison api.DebugCompareResponse) ([]byte, error) {
	evidence, err := json.Marshal(api.ReleasePerformanceSnapshotEvidence{
		Comparison: comparison, TraceBreakdowns: []api.DebugCompareTraceBreakdown{},
		MinimumRequests: api.RouteHealthMinLatencyRequests,
	})
	if err != nil {
		return nil, err
	}
	if len(evidence) > SnapshotMaxEvidenceBytes {
		return nil, errors.New("the automatic performance snapshot exceeds the evidence size limit")
	}
	return evidence, nil
}
