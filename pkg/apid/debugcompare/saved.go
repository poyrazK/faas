package debugcompare

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func selectSavedComparison(ctx context.Context, out *api.DebugCompareResponse, req api.DebugCompareRequest, retentionDays int, now time.Time, resolve ResolveCutover) (bounds, bounds, *api.Problem) {
	paired := req.BeforeAfter != nil
	before, after, problem := parseSavedWindows(req, retentionDays, now, paired)
	if problem != nil {
		return bounds{}, bounds{}, problem
	}
	if !isCompleteMinute(before.start) || !isCompleteMinute(before.end) ||
		!isCompleteMinute(after.start) || !isCompleteMinute(after.end) {
		return bounds{}, bounds{}, api.NewProblem(http.StatusConflict, "release_comparison_window_unaligned",
			"Saved window cuts through telemetry minutes", "Choose a new comparison window using complete telemetry minutes.")
	}
	if !paired {
		setSharedWindow(out, before, false)
		return before, before, nil
	}
	if out.Source == out.Mirror {
		return bounds{}, bounds{}, api.ErrValidation("before_after requires distinct deployments")
	}
	view := &api.DebugCompareBeforeAfter{Source: "manual"}
	if req.BeforeAfter.BaselineUntil == "" && req.BeforeAfter.TargetUntil == "" {
		cutover, problem := resolveRecordedCutover(ctx, out.Source, out.Mirror, now, resolve)
		if problem != nil {
			return bounds{}, bounds{}, problem
		}
		if !before.end.Equal(cutover.Truncate(time.Minute)) ||
			after.start.Before(nextCompleteMinute(cutover)) ||
			!isCompleteMinute(after.end) || after.end.After(settledTelemetryUntil(now)) {
			return bounds{}, bounds{}, api.ErrValidation("saved windows must fit the recorded handoff and settled telemetry minutes")
		}
		view.Source, view.CutoverAt = "recorded_handoff", cutover.Format(time.RFC3339Nano)
	} else {
		baselineEnd, baselineErr := time.Parse(time.RFC3339Nano, req.BeforeAfter.BaselineUntil)
		targetEnd, targetErr := time.Parse(time.RFC3339Nano, req.BeforeAfter.TargetUntil)
		if baselineErr != nil || targetErr != nil || !baselineEnd.Equal(before.end) || !targetEnd.Equal(after.end) {
			return bounds{}, bounds{}, api.ErrValidation("manual ends must match the saved windows")
		}
	}
	view.BaselineWindow = windowEvidence(before, false, false)
	view.TargetWindow = windowEvidence(after, false, false)
	out.BeforeAfter = view
	return before, after, nil
}

func parseSavedWindows(req api.DebugCompareRequest, retentionDays int, now time.Time, paired bool) (bounds, bounds, *api.Problem) {
	if req.Since != "" || req.Until != "" || (req.Windows.Target != nil) != paired {
		return bounds{}, bounds{}, api.ErrValidation("use one saved interval for a shared comparison or two for before/after")
	}
	before, valid := savedInterval(req.Windows.Baseline, now)
	if !valid {
		return bounds{}, bounds{}, api.ErrValidation("saved intervals must have RFC3339 bounds in order and at or before now")
	}
	after := before
	if paired {
		after, valid = savedInterval(*req.Windows.Target, now)
		if !valid {
			return bounds{}, bounds{}, api.ErrValidation("saved intervals must have RFC3339 bounds in order and at or before now")
		}
	}
	if retentionDays > 0 {
		floor := now.Add(-time.Duration(retentionDays) * 24 * time.Hour)
		if before.start.Before(floor) || after.start.Before(floor) {
			return bounds{}, bounds{}, api.NewProblem(http.StatusConflict, "release_comparison_window_expired",
				"Saved telemetry has expired", "The saved comparison window is outside current telemetry retention. Choose a new window to compare.")
		}
	}
	return before, after, nil
}

func savedInterval(input api.DebugCompareInterval, now time.Time) (bounds, bool) {
	start, startErr := time.Parse(time.RFC3339Nano, input.Start)
	end, endErr := time.Parse(time.RFC3339Nano, input.End)
	return bounds{start: start.UTC(), end: end.UTC()}, startErr == nil && endErr == nil && start.Before(end) && !end.After(now)
}

func settledTelemetryUntil(now time.Time) time.Time {
	return now.UTC().Add(-api.RequestAnalyticsSettleLag).Truncate(time.Minute)
}

func isCompleteMinute(at time.Time) bool {
	return at.Equal(at.Truncate(time.Minute))
}
