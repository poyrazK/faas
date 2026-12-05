package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

// RouteLatencyStartupBreakdown compares retained latency by cold-start status.
type RouteLatencyStartupBreakdown struct {
	Warm                      RouteLatencyStartupCohort  `json:"warm"`
	ColdStart                 RouteLatencyStartupCohort  `json:"cold_start"`
	BaselineColdStartSharePct float64                    `json:"baseline_cold_start_share_pct"`
	CurrentColdStartSharePct  float64                    `json:"current_cold_start_share_pct"`
	MinimumRequests           int64                      `json:"minimum_requests"`
	Wake                      *RouteLatencyColdStartWake `json:"wake,omitempty"`
}

type RouteLatencyStartupCohort struct {
	api.DebugRouteLatencyCohort
	Status string `json:"status"`
}

type RouteLatencyColdStartWake struct {
	Status               string    `json:"status"`
	Reason               string    `json:"reason,omitempty"`
	Summary              string    `json:"summary"`
	StartupMS            *int64    `json:"startup_ms,omitempty"`
	Request              *Recovery `json:"request,omitempty"`
	Timeline             *Recovery `json:"timeline,omitempty"`
	TimelineAvailability string    `json:"timeline_availability,omitempty"`
}

func selectStartupCohort(group string, warm, cold api.DebugRouteLatencyCohort) api.DebugRouteLatencyCohort {
	if group == "cold-start" {
		return cold
	}
	return warm
}

func (b *RouteLatencyStartupBreakdown) shouldInspectWake() bool {
	if b == nil {
		return false
	}
	before, current := b.ColdStart.Baseline.P95MS, b.ColdStart.Current.P95MS
	return b.CurrentColdStartSharePct > b.BaselineColdStartSharePct ||
		(before != nil && current != nil && *before > 0 && *current > routeLatencyTarget(*before))
}

func (m *management) captureColdStartWake(ctx context.Context, target incidentRequestScope, finding api.DebugRouteLatencyFinding, slow *api.DebugRequestEvidenceResponse) *RouteLatencyColdStartWake {
	unavailable := &RouteLatencyColdStartWake{Status: "unavailable", Reason: "cold_start_wake_unavailable",
		Summary: "A verified wake association was unavailable for a cold-start request in the current window."}
	if slow != nil {
		if wake := m.projectColdStartWake(target.app, *slow); wake != nil {
			return wake
		}
	}
	candidate := finding.ColdStartSample
	if candidate == nil || !validRouteLatencySample(*candidate, finding.Current) ||
		(slow != nil && candidate.RequestID == slow.Request.ID) {
		return unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	ev, err := m.readRouteLatencySample(ctx, target, finding.Route, *candidate)
	if err == nil {
		if wake := m.projectColdStartWake(target.app, ev); wake != nil {
			return wake
		}
	}
	return unavailable
}

func (m *management) projectColdStartWake(app string, ev api.DebugRequestEvidenceResponse) *RouteLatencyColdStartWake {
	if !ev.Request.ColdBoot || ev.Request.Count != 1 {
		return nil
	}
	wake := m.projectRequestWake(app, ev.Request)
	if wake.Status != "observed" || wake.TimelineArguments == nil {
		return nil
	}
	args := wake.TimelineArguments
	return &RouteLatencyColdStartWake{Status: "available", Summary: "A cold-start request in the current window has a recorded wake.",
		StartupMS: recordedStartupMS(ev), Request: RequestEvidenceRecovery(app, ev.Request.ID), TimelineAvailability: wake.TimelineAvailability,
		Timeline: &Recovery{Action: "inspect", Tool: wake.TimelineTool, Toolsets: []string{ToolsetDiagnose},
			Arguments: map[string]any{"app": args.App, "wake_id": args.WakeID, "limit": args.Limit}}}
}

func projectRouteLatencyStartupBreakdown(finding api.DebugRouteLatencyFinding) *RouteLatencyStartupBreakdown {
	breakdown := finding.StartupBreakdown
	if !validLatencyStartupBreakdown(breakdown, finding.Baseline.RequestCount, finding.Current.RequestCount) {
		return nil
	}
	warm, cold := breakdown.Warm, breakdown.ColdStart
	cohort := func(windows api.DebugRouteLatencyCohort) RouteLatencyStartupCohort {
		status := "comparable"
		if windows.Baseline.P95MS == nil || windows.Current.P95MS == nil {
			status = "insufficient_traffic"
		}
		return RouteLatencyStartupCohort{DebugRouteLatencyCohort: windows, Status: status}
	}
	return &RouteLatencyStartupBreakdown{Warm: cohort(warm), ColdStart: cohort(cold), MinimumRequests: api.RouteHealthMinLatencyRequests,
		BaselineColdStartSharePct: 100 * float64(cold.Baseline.RequestCount) / float64(finding.Baseline.RequestCount),
		CurrentColdStartSharePct:  100 * float64(cold.Current.RequestCount) / float64(finding.Current.RequestCount)}
}

func validLatencyStartupBreakdown(b *api.DebugRouteLatencyStartupBreakdown, beforeCount, currentCount int64) bool {
	return b != nil && beforeCount > 0 && currentCount > 0 &&
		validLatencyStartupWindow(api.DebugRouteLatencyStartupWindow{Warm: b.Warm.Baseline, ColdStart: b.ColdStart.Baseline}, beforeCount) &&
		validLatencyStartupWindow(api.DebugRouteLatencyStartupWindow{Warm: b.Warm.Current, ColdStart: b.ColdStart.Current}, currentCount)
}

func validLatencyStartupWindow(window api.DebugRouteLatencyStartupWindow, count int64) bool {
	return count >= 0 && validLatencyStartupCohort(window.Warm) && validLatencyStartupCohort(window.ColdStart) &&
		window.Warm.RequestCount <= count && window.ColdStart.RequestCount == count-window.Warm.RequestCount
}

func validLatencyStartupCohort(window api.DebugRouteLatencyCohortWindow) bool {
	if window.RequestCount < 0 {
		return false
	}
	if window.RequestCount < api.RouteHealthMinLatencyRequests {
		return window.P95MS == nil
	}
	return window.P95MS != nil && *window.P95MS >= 0 && *window.P95MS <= api.MCPRequestMinLatencyMaxMS
}
