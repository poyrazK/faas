package main

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routehealth"
	"github.com/onebox-faas/faas/pkg/routemonitor"
)

const rollbackTrafficReportMaxAge = 2 * api.RouteHealthWindow

type rollbackTrafficPreview struct {
	Status           string                 `json:"status"`
	Reason           string                 `json:"reason,omitempty"`
	GuardRegressions bool                   `json:"guard_regressions"`
	WindowSeconds    int32                  `json:"window_seconds,omitempty"`
	DeploymentID     string                 `json:"source_deployment_id,omitempty"`
	MonitorRevision  int64                  `json:"monitor_revision,omitempty"`
	WindowStart      *time.Time             `json:"window_start,omitempty"`
	WindowEnd        *time.Time             `json:"window_end,omitempty"`
	Stages           []rollbackTrafficSplit `json:"stages,omitempty"`
}

type rollbackTrafficSplit struct {
	TrafficPercent int                     `json:"traffic_percent"`
	Status         string                  `json:"status"`
	Signals        []rollbackTrafficSignal `json:"signals"`
}

type rollbackTrafficSignal struct {
	Method                        string `json:"method"`
	Path                          string `json:"path"`
	Metric                        string `json:"metric"`
	Status                        string `json:"status"`
	MinimumObservedPerMinute      int64  `json:"minimum_observed_per_minute"`
	EstimatedTargetPerMinute      int64  `json:"estimated_target_per_minute"`
	EstimatedPredecessorPerMinute int64  `json:"estimated_predecessor_per_minute"`
	RequiredPerDeploymentMinute   int64  `json:"required_per_deployment_per_minute"`
	EstimatedTargetPerWindow      *int64 `json:"estimated_target_per_window,omitempty"`
	EstimatedPredecessorPerWindow *int64 `json:"estimated_predecessor_per_window,omitempty"`
	RequiredPerDeploymentWindow   int64  `json:"required_per_deployment_per_window,omitempty"`
}

func parseRollbackTrafficWindow(value string) (int32, error) {
	window, err := time.ParseDuration(value)
	if err != nil || window != api.RollbackExtendedTrafficWindowSeconds*time.Second {
		return 0, fmt.Errorf("--traffic-window must be 3m")
	}
	return api.RollbackExtendedTrafficWindowSeconds, nil
}

func buildRollbackTrafficPreview(report api.RouteMonitorReport, guard bool, seconds int32, now time.Time) rollbackTrafficPreview {
	preview := rollbackTrafficPreview{Status: "unavailable", GuardRegressions: guard, WindowSeconds: seconds}
	switch {
	case routemonitor.ValidateReport(report) != nil:
		preview.Reason = "invalid_monitor_report"
	case !report.Enabled:
		preview.Reason = "monitor_disabled"
	case report.Revision <= 0:
		preview.Reason = "invalid_monitor_report"
	case report.CheckedAt.Before(now.Add(-rollbackTrafficReportMaxAge)) || report.CheckedAt.After(now.Add(api.RouteHealthIngestionLag)):
		preview.Reason = "monitor_report_outside_freshness_window"
	case report.Reason != "budgets_satisfied" && report.Reason != "sustained_budget_violation" && report.Reason != "evidence_incomplete_or_unsettled":
		preview.Reason = report.Reason
	case report.ObservationAnchor == nil || report.ObservationAnchor.IsZero() || routehealth.Windows(report.CheckedAt)[0].Start.Before(*report.ObservationAnchor):
		preview.Reason = "awaiting_settled_windows"
	}
	if preview.Reason != "" {
		return preview
	}

	var signals []rollbackTrafficSignal
	var hasErrors, hasLatency bool
	for _, finding := range report.Routes {
		route := finding.Route
		first := finding.Windows[0].Observed
		requests, latencySamples := first.Requests, routehealth.LatencySamples(first)
		for _, window := range finding.Windows {
			counts := window.Observed
			samples := routehealth.LatencySamples(counts)
			if route.MaxP95MS > 0 && (samples < 0 || samples > counts.Requests) {
				preview.Reason = "invalid_monitor_report"
				return preview
			}
			requests, latencySamples = min(requests, counts.Requests), min(latencySamples, samples)
		}
		if route.Max5xxRateBPS != nil {
			hasErrors = true
			signals = append(signals, rollbackTrafficSignal{Method: route.Method, Path: route.Path, Metric: "5xx",
				MinimumObservedPerMinute: requests, RequiredPerDeploymentMinute: api.RouteHealthMinRequests})
		}
		if route.MaxP95MS > 0 {
			hasLatency = true
			signals = append(signals, rollbackTrafficSignal{Method: route.Method, Path: route.Path, Metric: "p95",
				MinimumObservedPerMinute: latencySamples, RequiredPerDeploymentMinute: api.RouteHealthMinLatencyRequests})
		}
	}
	if !hasErrors || !hasLatency {
		preview.Reason = "missing_route_budgets"
		return preview
	}

	windows := routehealth.Windows(report.CheckedAt)
	preview.Status = "likely_sufficient"
	preview.DeploymentID, preview.MonitorRevision = report.DeploymentID, report.Revision
	preview.WindowStart, preview.WindowEnd = &windows[0].Start, &windows[len(windows)-1].End
	for _, percent := range [...]int{10, 50} {
		stage := rollbackTrafficSplit{TrafficPercent: percent, Status: "likely_sufficient"}
		for _, signal := range signals {
			samples := signal.MinimumObservedPerMinute
			signal.EstimatedTargetPerMinute = rollbackShare(samples, percent)
			signal.EstimatedPredecessorPerMinute = rollbackShare(samples, 100-percent)
			target, predecessor := signal.EstimatedTargetPerMinute, signal.EstimatedPredecessorPerMinute
			if seconds > 0 {
				minutes := int(time.Duration(seconds) * time.Second / time.Minute)
				target, predecessor = rollbackShare(samples, percent*minutes), rollbackShare(samples, (100-percent)*minutes)
				signal.EstimatedTargetPerWindow, signal.EstimatedPredecessorPerWindow = new(target), new(predecessor)
				signal.RequiredPerDeploymentWindow = signal.RequiredPerDeploymentMinute
			}
			signal.Status = "likely_sufficient"
			if target < signal.RequiredPerDeploymentMinute || guard && predecessor < signal.RequiredPerDeploymentMinute {
				signal.Status, stage.Status, preview.Status = "likely_sparse", "likely_sparse", "likely_sparse"
			}
			stage.Signals = append(stage.Signals, signal)
		}
		preview.Stages = append(preview.Stages, stage)
	}
	return preview
}

// Round the projection down and saturate counts outside the representable range.
func rollbackShare(samples int64, percent int) int64 {
	share := int64(percent)
	whole, remainder := samples/100, samples%100*share/100
	if whole > (math.MaxInt64-remainder)/share {
		return math.MaxInt64
	}
	return whole*share + remainder
}

func (p rollbackTrafficPreview) lines() []string {
	heading := "Progressive traffic estimate"
	unit := "min"
	if p.WindowSeconds != 0 {
		heading += " for the " + (time.Duration(p.WindowSeconds) * time.Second).String() + " fallback"
		unit = "window"
	}
	lines := []string{heading + " · " + strings.ReplaceAll(p.Status, "_", " ")}
	if p.Reason != "" {
		return append(lines, "  "+strings.ReplaceAll(p.Reason, "_", " "))
	}
	lines = append(lines, "  Based on the lower sample count from the last two settled minutes.")
	for _, stage := range p.Stages {
		lines = append(lines, fmt.Sprintf("  %d%% target traffic · %s", stage.TrafficPercent, strings.ReplaceAll(stage.Status, "_", " ")))
		for _, signal := range stage.Signals {
			if signal.Status != "likely_sparse" && p.WindowSeconds == 0 {
				continue
			}
			target, predecessor := signal.EstimatedTargetPerMinute, signal.EstimatedPredecessorPerMinute
			if signal.EstimatedTargetPerWindow != nil {
				target, predecessor = *signal.EstimatedTargetPerWindow, *signal.EstimatedPredecessorPerWindow
			}
			samples := fmt.Sprintf("~%d target samples/%s, need %d", target, unit, signal.RequiredPerDeploymentMinute)
			if p.GuardRegressions {
				samples = fmt.Sprintf("~%d target and ~%d predecessor samples/%s, need %d each",
					target, predecessor, unit, signal.RequiredPerDeploymentMinute)
			}
			lines = append(lines, fmt.Sprintf("    %s %s · %s · %s", signal.Method, signal.Path, signal.Metric, samples))
		}
	}
	return lines
}
