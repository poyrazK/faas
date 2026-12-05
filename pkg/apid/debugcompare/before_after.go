package debugcompare

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// RecordedCutover verifies that the selected baseline had all traffic and the
// target took all traffic in its first committed publication.
func RecordedCutover(baselineID string, evidence api.ReleaseDiffBaseline) time.Time {
	before := evidence.ServingBefore
	if evidence.Source != api.ReleaseDiffRecordedAtFirstTraffic || !evidence.EnteredAtFullTraffic ||
		len(before) != 1 || before[0].TrafficPercent != 100 {
		return time.Time{}
	}
	previous, previousErr := uuid.Parse(before[0].DeploymentID)
	baseline, baselineErr := uuid.Parse(baselineID)
	if previousErr != nil || baselineErr != nil || previous == uuid.Nil || previous != baseline {
		return time.Time{}
	}
	cutover, _ := time.Parse(time.RFC3339Nano, evidence.RecordedAt)
	return cutover
}

func selectBeforeAfter(ctx context.Context, out *api.DebugCompareResponse, req api.DebugCompareRequest, retentionDays int, now time.Time, resolve ResolveCutover) (bounds, bounds, *api.Problem) {
	since := req.Since
	if strings.TrimSpace(since) == "" {
		since = "30m"
	}
	duration, ok := lookback(since)
	if !ok {
		return bounds{}, bounds{}, api.ErrValidation("since must be a positive duration or whole days")
	}
	var before, after bounds
	var problem *api.Problem
	view := &api.DebugCompareBeforeAfter{Source: "manual"}
	settlingClamped := false
	if req.BeforeAfter.BaselineUntil == "" && req.BeforeAfter.TargetUntil == "" {
		duration = duration.Truncate(time.Minute)
		if duration == 0 {
			return bounds{}, bounds{}, api.ErrValidation("a recorded cutover comparison requires at least one minute per window")
		}
		cutover, problem := resolveRecordedCutover(ctx, out.Source, out.Mirror, now, resolve)
		if problem != nil {
			return bounds{}, bounds{}, problem
		}
		view.Source, view.CutoverAt = "recorded_handoff", cutover.UTC().Format(time.RFC3339Nano)
		before, after, settlingClamped = cutoverWindows(cutover.UTC(), duration, now)
		if !after.start.Before(after.end) {
			return bounds{}, bounds{}, api.NewProblem(http.StatusConflict, "release_cutover_telemetry_pending",
				"Target window is settling", "After-cutover traffic will be available once the first complete telemetry minute settles.")
		}
	} else {
		baselineEnd, baselineErr := time.Parse(time.RFC3339Nano, req.BeforeAfter.BaselineUntil)
		targetEnd, targetErr := time.Parse(time.RFC3339Nano, req.BeforeAfter.TargetUntil)
		if baselineErr != nil || targetErr != nil || baselineEnd.After(now) || targetEnd.After(now) ||
			!isCompleteMinute(baselineEnd) || !isCompleteMinute(targetEnd) {
			return bounds{}, bounds{}, api.ErrValidation("baseline_until and target_until must both be RFC3339 minute boundaries at or before now")
		}
		before = bounds{start: baselineEnd.Add(-duration), end: baselineEnd}
		after = bounds{start: targetEnd.Add(-duration), end: targetEnd}
	}
	before, baselineClamped, problem := retainedWindow(before, retentionDays, now, "baseline")
	if problem != nil {
		return bounds{}, bounds{}, problem
	}
	after, targetClamped, problem := retainedWindow(after, retentionDays, now, "target")
	if problem != nil {
		return bounds{}, bounds{}, problem
	}
	view.BaselineWindow = windowEvidence(before, baselineClamped, false)
	view.TargetWindow = windowEvidence(after, targetClamped, settlingClamped)
	out.BeforeAfter = view
	return before, after, nil
}

func resolveRecordedCutover(ctx context.Context, source, target string, now time.Time, resolve ResolveCutover) (time.Time, *api.Problem) {
	if resolve != nil {
		cutover, problem := resolve(ctx, source, target)
		if problem != nil {
			return time.Time{}, problem
		}
		if !cutover.IsZero() && !cutover.After(now) {
			return cutover.UTC(), nil
		}
	}
	return time.Time{}, api.NewProblem(http.StatusConflict, "release_cutover_unavailable",
		"Recorded cutover unavailable", "There is no confirmed full traffic handoff for this release pair. Select both windows manually.")
}

func cutoverWindows(cutover time.Time, duration time.Duration, now time.Time) (bounds, bounds, bool) {
	beforeEnd := cutover.Truncate(time.Minute)
	// Successful traffic is folded into minute buckets. A bucket spanning
	// the handoff cannot be assigned to either side as a complete minute.
	afterStart := nextCompleteMinute(cutover)
	requestedEnd := afterStart.Add(duration)
	settledUntil := settledTelemetryUntil(now)
	afterEnd := requestedEnd
	if settledUntil.Before(afterEnd) {
		afterEnd = settledUntil
	}
	return bounds{start: beforeEnd.Add(-duration), end: beforeEnd},
		bounds{start: afterStart, end: afterEnd}, afterEnd.Before(requestedEnd)
}

func windowEvidence(w bounds, retentionClamped, settlingClamped bool) api.DebugCompareWindow {
	return api.DebugCompareWindow{
		Start: w.start.UTC().Format(time.RFC3339Nano), End: w.end.UTC().Format(time.RFC3339Nano),
		RetentionClamped: retentionClamped, SettlingClamped: settlingClamped,
	}
}
