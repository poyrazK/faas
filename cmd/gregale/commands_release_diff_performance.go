package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/debugcompare"
)

type releaseDiffPerformance struct {
	Status                 string                              `json:"status"`
	BaselineDeploymentID   string                              `json:"baseline_deployment_id,omitempty"`
	TargetDeploymentID     string                              `json:"target_deployment_id"`
	WindowStart            string                              `json:"window_start,omitempty"`
	WindowEnd              string                              `json:"window_end,omitempty"`
	ServerErrorMinRequests int64                               `json:"server_error_min_requests,omitempty"`
	SlowRequestThresholdMS int                                 `json:"slow_request_threshold_ms,omitempty"`
	TraceBreakdown         *api.DebugCompareTraceBreakdown     `json:"trace_breakdown,omitempty"`
	RetentionClamped       *bool                               `json:"retention_clamped,omitempty"`
	RolloutStage           *api.DebugCompareRolloutStageResult `json:"rollout_stage,omitempty"`
	BeforeAfter            *api.DebugCompareBeforeAfter        `json:"before_after,omitempty"`
	Routes                 []releaseDiffPerformanceRoute       `json:"routes"`
	Problem                *api.Problem                        `json:"problem,omitempty"`
	Message                string                              `json:"message,omitempty"`
}

type releaseDiffPerformanceRoute struct {
	Route                  string                     `json:"route"`
	Baseline               releaseDiffPerformanceSide `json:"baseline"`
	Target                 releaseDiffPerformanceSide `json:"target"`
	P95DeltaMS             *int                       `json:"p95_delta_ms,omitempty"`
	Evidence               string                     `json:"evidence"`
	ServerErrorRateDeltaPP *float64                   `json:"server_error_rate_delta_pp,omitempty"`
	ServerErrorEvidence    string                     `json:"server_error_evidence,omitempty"`
}

type releaseDiffPerformanceSide struct {
	Count                  int64    `json:"count"`
	P95MS                  *int     `json:"p95_ms,omitempty"`
	ServerErrors           *int64   `json:"server_errors,omitempty"`
	ServerErrorRatePercent *float64 `json:"server_error_rate_percent,omitempty"`
	SlowRequests           *int64   `json:"slow_requests,omitempty"`
	SlowRequestRatePercent *float64 `json:"slow_request_rate_percent,omitempty"`
}

func readReleaseDiffPerformance(ctx context.Context, client *api.Client, diff api.ReleaseDiff, req api.DebugCompareRequest) releaseDiffPerformance {
	result := releaseDiffPerformance{
		Status: "unavailable", TargetDeploymentID: diff.To.DeploymentID, Routes: []releaseDiffPerformanceRoute{},
	}
	if diff.From == nil {
		result.Message = "Choose a baseline with --against <id|vN>."
		if diff.RetainedBaseline != nil {
			result.Message = "The recorded baseline was pruned. Choose an available deployment with --against <id|vN>."
		}
		return result
	}
	result.BaselineDeploymentID = diff.From.DeploymentID
	baseline, baselineErr := uuid.Parse(result.BaselineDeploymentID)
	target, targetErr := uuid.Parse(result.TargetDeploymentID)
	if baselineErr != nil || targetErr != nil || baseline == uuid.Nil || target == uuid.Nil || baseline == target {
		result.Message = "Choose two distinct releases to compare performance."
		return result
	}
	if req.BeforeAfter != nil && req.BeforeAfter.BaselineUntil == "" && req.BeforeAfter.TargetUntil == "" &&
		diff.Baseline != nil && diff.Baseline.ProjectActivation != nil {
		result.Problem = api.NewProblem(http.StatusConflict, "release_cutover_unavailable",
			"Recorded cutover unavailable", "For this project activation, set both --baseline-until and --target-until to compare the intended windows.")
		return result
	}
	req.Source, req.Mirror = result.BaselineDeploymentID, result.TargetDeploymentID
	if req.Since == "" && req.RolloutStage == nil {
		req.Since = "1h"
		if req.BeforeAfter != nil {
			req.Since = "30m"
		}
	}
	resp, err := client.CompareAppDebugDeploymentWindows(ctx, diff.App, req)
	if err != nil {
		var apiErr *api.APIError
		if errors.As(err, &apiErr) {
			result.Problem = &apiErr.Problem
		} else {
			result.Message = "Could not read deployment performance. Retry in a moment."
		}
		return result
	}
	if resp.Source != baseline.String() || resp.Mirror != target.String() || resp.RouteFilter != req.Route || !result.setWindows(resp, req) {
		result.Message = "Performance evidence is unavailable for the selected pair and window."
		return result
	}
	result.Status = "available"
	var minimum int64
	if result.RolloutStage != nil {
		result.Status = result.RolloutStage.Status
		if result.RolloutStage.Window == nil {
			return result
		}
		minimum = result.RolloutStage.MinimumRequests
	}
	if resp.ServerErrorMinRequests > 0 {
		result.ServerErrorMinRequests = resp.ServerErrorMinRequests
	}
	if resp.SlowRequestThresholdMS > 0 {
		result.SlowRequestThresholdMS = resp.SlowRequestThresholdMS
	}
	if req.TraceBreakdown {
		trace := resp.TraceBreakdown
		if trace == nil || trace.Route != req.Route || trace.SlowRequestThresholdMS <= 0 || trace.SlowRequestThresholdMS != resp.SlowRequestThresholdMS {
			result.Status = "unavailable"
			result.Message = "Trace breakdown is unavailable for this comparison."
			return result
		}
		result.TraceBreakdown = trace
	}
	for _, stats := range resp.Routes {
		if !debugcompare.IsNamedRoute(stats.Route) {
			continue
		}
		row := releaseDiffPerformanceRoute{
			Route:    stats.Route,
			Baseline: performanceSide(stats.SourceN, stats.SourceP95, stats.SourceServerErrors),
			Target:   performanceSide(stats.MirrorN, stats.MirrorP95, stats.MirrorServerErrors),
		}
		switch {
		case row.Baseline.Count == 0 && row.Target.Count == 0:
			continue
		case row.Baseline.Count == 0:
			row.Evidence = "missing_baseline_samples"
		case row.Target.Count == 0:
			row.Evidence = "missing_target_samples"
		case row.Baseline.Count < minimum || row.Target.Count < minimum:
			row.Evidence = "insufficient_samples"
		default:
			row.Evidence = "comparable"
			delta := *row.Target.P95MS - *row.Baseline.P95MS
			row.P95DeltaMS = &delta
		}
		if row.Baseline.Count < minimum {
			row.Baseline.P95MS = nil
		}
		if row.Target.Count < minimum {
			row.Target.P95MS = nil
		}
		if result.ServerErrorMinRequests > 0 {
			row.compareServerErrors(result.ServerErrorMinRequests)
		}
		if result.SlowRequestThresholdMS > 0 {
			if rate := performanceRequestRate(row.Baseline.Count, stats.SourceSlowRequests); rate != nil {
				row.Baseline.SlowRequests, row.Baseline.SlowRequestRatePercent = stats.SourceSlowRequests, rate
			}
			if rate := performanceRequestRate(row.Target.Count, stats.MirrorSlowRequests); rate != nil {
				row.Target.SlowRequests, row.Target.SlowRequestRatePercent = stats.MirrorSlowRequests, rate
			}
		}
		result.Routes = append(result.Routes, row)
	}
	return result
}

func parseReleaseDiffRolloutStage(value string) (*api.DebugCompareRolloutStageRequest, bool) {
	switch value {
	case "":
		return nil, true
	case "latest":
		return &api.DebugCompareRolloutStageRequest{}, true
	case "list":
		return &api.DebugCompareRolloutStageRequest{List: true}, true
	}
	if step, err := strconv.ParseInt(value, 10, 32); err == nil && step > 0 {
		return &api.DebugCompareRolloutStageRequest{Step: int(step)}, true
	}
	if id, err := uuid.Parse(value); err == nil && id != uuid.Nil {
		return &api.DebugCompareRolloutStageRequest{ID: id.String()}, true
	}
	return nil, false
}

func (result *releaseDiffPerformance) setRolloutStage(view *api.DebugCompareRolloutStageResult, selected api.DebugCompareRolloutStageRequest) bool {
	if view == nil {
		return false
	}
	if selected.List {
		if view.Stage != nil || view.Window != nil || (view.Status != api.DebugRolloutAvailable && view.Status != api.DebugRolloutHistoryUnavailable) {
			return false
		}
	} else if view.Stage == nil {
		if view.Status != api.DebugRolloutHistoryUnavailable && view.Status != api.DebugRolloutStageUnavailable {
			return false
		}
	} else {
		stage := view.Stage
		if (selected.ID != "" && stage.ID != selected.ID) || (selected.Step > 0 && stage.Step != selected.Step) {
			return false
		}
		if view.Status == api.DebugRolloutAvailable || view.Status == api.DebugRolloutInsufficientSamples {
			if view.Window == nil || view.MinimumRequests <= 0 {
				return false
			}
			from, to, valid := performanceBounds(view.Window.Start, view.Window.End)
			if !valid || from.Before(stage.StartedAt) || (stage.EndedAt != nil && to.After(*stage.EndedAt)) {
				return false
			}
		}
	}
	result.RolloutStage = view
	return true
}

func (result *releaseDiffPerformance) setWindows(resp api.DebugCompareResponse, req api.DebugCompareRequest) bool {
	if req.RolloutStage != nil {
		return result.setRolloutStage(resp.RolloutStage, *req.RolloutStage)
	}
	if resp.RolloutStage != nil {
		return false
	}
	if req.BeforeAfter == nil {
		start, end, valid := performanceBounds(resp.WindowStart, resp.WindowEnd)
		if !valid || resp.RetentionClamped == nil || resp.BeforeAfter != nil || !performanceWindowEndsAt(end, req.Until) {
			return false
		}
		result.WindowStart, result.WindowEnd = start.UTC().Format(time.RFC3339Nano), end.UTC().Format(time.RFC3339Nano)
		result.RetentionClamped = resp.RetentionClamped
		return true
	}
	view := resp.BeforeAfter
	if view == nil {
		return false
	}
	baseStart, baseEnd, baseValid := performanceBounds(view.BaselineWindow.Start, view.BaselineWindow.End)
	targetStart, targetEnd, targetValid := performanceBounds(view.TargetWindow.Start, view.TargetWindow.End)
	if !baseValid || !targetValid {
		return false
	}
	if req.BeforeAfter.BaselineUntil != "" {
		if view.Source != "manual" || view.CutoverAt != "" ||
			!performanceWindowEndsAt(baseEnd, req.BeforeAfter.BaselineUntil) ||
			!performanceWindowEndsAt(targetEnd, req.BeforeAfter.TargetUntil) {
			return false
		}
	} else {
		cutover, err := time.Parse(time.RFC3339Nano, view.CutoverAt)
		if view.Source != "recorded_handoff" || err != nil || cutover.Before(baseEnd) || cutover.After(targetStart) {
			return false
		}
	}
	view.BaselineWindow.Start, view.BaselineWindow.End = baseStart.UTC().Format(time.RFC3339Nano), baseEnd.UTC().Format(time.RFC3339Nano)
	view.TargetWindow.Start, view.TargetWindow.End = targetStart.UTC().Format(time.RFC3339Nano), targetEnd.UTC().Format(time.RFC3339Nano)
	result.BeforeAfter = view
	return true
}

func performanceBounds(start, end string) (time.Time, time.Time, bool) {
	from, startErr := time.Parse(time.RFC3339Nano, start)
	to, endErr := time.Parse(time.RFC3339Nano, end)
	return from, to, startErr == nil && endErr == nil && from.Before(to)
}

func performanceWindowEndsAt(end time.Time, until string) bool {
	if until == "" {
		return true
	}
	requested, err := time.Parse(time.RFC3339Nano, until)
	return err == nil && end.Equal(requested)
}

func performanceSide(count int64, p95 int, serverErrors *int64) releaseDiffPerformanceSide {
	if count <= 0 {
		return releaseDiffPerformanceSide{}
	}
	side := releaseDiffPerformanceSide{Count: count, P95MS: &p95}
	if rate := performanceRequestRate(count, serverErrors); rate != nil {
		side.ServerErrors, side.ServerErrorRatePercent = serverErrors, rate
	}
	return side
}

func performanceRequestRate(total int64, count *int64) *float64 {
	if total <= 0 || count == nil || *count < 0 || *count > total {
		return nil
	}
	rate := float64(*count) / float64(total) * 100
	return &rate
}

func (row *releaseDiffPerformanceRoute) compareServerErrors(minimum int64) {
	switch {
	case row.Baseline.Count == 0:
		row.ServerErrorEvidence = "missing_baseline_samples"
	case row.Target.Count == 0:
		row.ServerErrorEvidence = "missing_target_samples"
	case row.Baseline.ServerErrorRatePercent == nil || row.Target.ServerErrorRatePercent == nil:
		row.ServerErrorEvidence = "unavailable"
	case row.Baseline.Count < minimum || row.Target.Count < minimum:
		row.ServerErrorEvidence = "insufficient_samples"
	default:
		row.ServerErrorEvidence = "comparable"
		delta := *row.Target.ServerErrorRatePercent - *row.Baseline.ServerErrorRatePercent
		row.ServerErrorRateDeltaPP = &delta
	}
}

func releaseDiffPerformanceLines(diff api.ReleaseDiff, result releaseDiffPerformance) []string {
	heading := "Performance impact"
	if diff.From != nil {
		heading += fmt.Sprintf(" (%s → %s)", releaseDiffRef(*diff.From), releaseDiffRef(diff.To))
	}
	lines := []string{heading}
	if result.Problem != nil {
		return append(lines, "  "+result.Problem.Error())
	}
	if result.Message != "" {
		return append(lines, "  "+result.Message)
	}
	if result.RolloutStage != nil {
		lines = append(lines, releaseDiffStageLines(result.RolloutStage)...)
		if result.RolloutStage.Window == nil {
			return lines
		}
	} else if view := result.BeforeAfter; view != nil {
		if view.CutoverAt != "" {
			lines = append(lines, "  Recorded handoff (UTC) "+view.CutoverAt)
		} else {
			lines = append(lines, "  Manually selected windows")
		}
		lines = append(lines, performanceWindowLine("Baseline", view.BaselineWindow), performanceWindowLine("Target", view.TargetWindow))
	} else {
		lines = append(lines, "  Window (UTC) "+result.WindowStart+" → "+result.WindowEnd)
		if result.RetentionClamped != nil && *result.RetentionClamped {
			lines = append(lines, "  Plan retention shortened this window.")
		}
	}
	if len(result.Routes) == 0 {
		lines = append(lines, "  No retained samples for named routes in the selected windows.")
	}
	for _, route := range result.Routes {
		line := fmt.Sprintf("  %q · %s → %s", route.Route, performanceSampleLabel(route.Baseline), performanceSampleLabel(route.Target))
		switch route.Evidence {
		case "missing_baseline_samples":
			line += " · Missing baseline samples"
		case "missing_target_samples":
			line += " · Missing target samples"
		case "insufficient_samples":
			line += " · Insufficient samples"
		case "comparable":
			line += fmt.Sprintf(" · %+d ms p95", *route.P95DeltaMS)
		}
		if route.ServerErrorEvidence != "" {
			line += fmt.Sprintf(" · 5xx %s → %s",
				performanceRequestRateLabel(route.Baseline.Count, route.Baseline.ServerErrors, route.Baseline.ServerErrorRatePercent),
				performanceRequestRateLabel(route.Target.Count, route.Target.ServerErrors, route.Target.ServerErrorRatePercent))
			switch route.ServerErrorEvidence {
			case "comparable":
				line += " · " + serverErrorDeltaLabel(*route.ServerErrorRateDeltaPP)
			case "insufficient_samples":
				line += fmt.Sprintf(" · Low 5xx samples (need %d requests per release)", result.ServerErrorMinRequests)
			case "unavailable":
				line += " · 5xx rate change unavailable"
			}
		}
		if result.SlowRequestThresholdMS > 0 {
			line += fmt.Sprintf(" · Slow (≥%d ms) %s → %s", result.SlowRequestThresholdMS,
				performanceRequestRateLabel(route.Baseline.Count, route.Baseline.SlowRequests, route.Baseline.SlowRequestRatePercent),
				performanceRequestRateLabel(route.Target.Count, route.Target.SlowRequests, route.Target.SlowRequestRatePercent))
		}
		lines = append(lines, line)
	}
	if trace := result.TraceBreakdown; trace != nil {
		lines = append(lines, "  Trace breakdown for "+trace.Route,
			traceCoverageLine("Baseline", trace.Baseline), traceCoverageLine("Target", trace.Target))
		for _, pattern := range trace.Patterns {
			lines = append(lines, fmt.Sprintf("    %s · %s → %s", tracePatternLabel(pattern.Kind),
				traceOccurrencesLabel(pattern.Baseline.Traces, trace.Baseline.UsableTraces),
				traceOccurrencesLabel(pattern.Target.Traces, trace.Target.UsableTraces)))
		}
	}
	return lines
}

func traceCoverageLine(label string, sample api.DebugCompareTraceCoverage) string {
	line := fmt.Sprintf("    %s · %d usable traces / %d requests inspected · %d retained slow requests",
		label, sample.UsableTraces, sample.InspectedRequests, sample.RetainedSlowRequests)
	if sample.SampleTruncated {
		line += " · newest requests sampled"
	}
	return line
}

func traceOccurrencesLabel(traces, usable int) string {
	if usable == 0 {
		return "—"
	}
	return fmt.Sprintf("%d/%d traces", traces, usable)
}

func tracePatternLabel(kind string) string {
	switch kind {
	case "postgresql":
		return "Postgres"
	case "other_database":
		return "Other database"
	case "outbound_http":
		return "Outbound HTTP"
	default:
		return kind
	}
}

func releaseDiffStageLines(view *api.DebugCompareRolloutStageResult) []string {
	lines := make([]string, 0, len(view.Stages)+2)
	for _, stage := range view.Stages {
		lines = append(lines, "  "+releaseDiffStageLabel(stage))
	}
	if view.Stage != nil {
		lines = append(lines, "  "+releaseDiffStageLabel(*view.Stage))
	}
	if view.Window != nil {
		lines = append(lines, performanceWindowLine("Shared", *view.Window))
	}
	switch view.Status {
	case api.DebugRolloutHistoryUnavailable:
		lines = append(lines, "  No recorded rollout stages for this release pair.")
	case api.DebugRolloutStageUnavailable:
		lines = append(lines, "  The requested rollout stage could not be verified for this release pair.")
	case api.DebugRolloutSettling:
		lines = append(lines, "  Rollout telemetry is still settling.")
	case api.DebugRolloutNoCompleteMinutes:
		lines = append(lines, "  The stage ended before a complete telemetry minute was available.")
	case api.DebugRolloutOutsideRetention:
		lines = append(lines, "  This stage is outside retained telemetry.")
	case api.DebugRolloutInsufficientSamples:
		lines = append(lines, fmt.Sprintf("  At least %d requests per release on a route are required for a p95 change.", view.MinimumRequests))
	}
	return lines
}

func releaseDiffStageLabel(stage api.DebugCompareRolloutStage) string {
	line := fmt.Sprintf("Stage %d · %d%% canary · %s · %s", stage.Step, stage.TargetTrafficPercent, stage.ID, stage.StartedAt.UTC().Format(time.RFC3339Nano))
	if stage.EndedAt != nil {
		line += " → " + stage.EndedAt.UTC().Format(time.RFC3339Nano)
	}
	return line
}

func performanceWindowLine(label string, window api.DebugCompareWindow) string {
	line := "  " + label + " window (UTC) " + window.Start + " → " + window.End
	if window.RetentionClamped {
		line += " · shortened by plan retention"
	}
	if window.SettlingClamped {
		line += " · more traffic is still settling"
	}
	return line
}

func performanceSampleLabel(side releaseDiffPerformanceSide) string {
	if side.P95MS == nil {
		return fmt.Sprintf("— (%d requests)", side.Count)
	}
	return fmt.Sprintf("%d ms p95 (%d requests)", *side.P95MS, side.Count)
}

func performanceRequestRateLabel(total int64, count *int64, percent *float64) string {
	if count == nil || percent == nil {
		return "—"
	}
	rate := fmt.Sprintf("%.2f%%", *percent)
	if value := *percent; value > 0 && value < 0.005 {
		rate = "<0.01%"
	}
	return fmt.Sprintf("%d/%d (%s)", *count, total, rate)
}

func serverErrorDeltaLabel(delta float64) string {
	if delta == 0 {
		return "0.00 pp"
	}
	if math.Abs(delta) < 0.005 {
		if delta < 0 {
			return "<0.01 pp decrease"
		}
		return "<0.01 pp increase"
	}
	return fmt.Sprintf("%+.2f pp", delta)
}
