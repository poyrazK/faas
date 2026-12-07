package mcpmanagement

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// RecoveryLatencyStartupBreakdown compares the startup groups independently of route-wide recovery.
type RecoveryLatencyStartupBreakdown struct {
	Before          *RecoveryLatencyStartupWindow `json:"before,omitempty"`
	Regressed       *RecoveryLatencyStartupWindow `json:"regressed,omitempty"`
	Current         *RecoveryLatencyStartupWindow `json:"current,omitempty"`
	Warm            RecoveryLatencyCohortVerdict  `json:"warm"`
	ColdStart       RecoveryLatencyCohortVerdict  `json:"cold_start"`
	MinimumRequests int64                         `json:"minimum_requests"`
}

type RecoveryLatencyStartupWindow struct {
	api.DebugRouteLatencyStartupWindow
	ColdStartSharePct *float64 `json:"cold_start_share_pct,omitempty"`
}

type RecoveryLatencyCohortVerdict struct {
	Verdict      string                     `json:"verdict"`
	Reason       string                     `json:"reason"`
	TargetP95MS  *int                       `json:"target_p95_ms,omitempty"`
	SampleStatus string                     `json:"sample_status,omitempty"`
	Sample       *RouteLatencyRequest       `json:"sample,omitempty"`
	Wake         *RouteLatencyColdStartWake `json:"wake,omitempty"`
}

func (b recoveryLatencyBaseline) startupRecoveryBreakdown() *RecoveryLatencyStartupBreakdown {
	s := b.StartupBreakdown
	if !validLatencyStartupBreakdown(s, b.Before.RequestCount, b.Regressed.RequestCount) {
		return nil
	}
	out := &RecoveryLatencyStartupBreakdown{MinimumRequests: api.RouteHealthMinLatencyRequests,
		Before:    recoveryLatencyStartupWindow(api.DebugRouteLatencyStartupWindow{Warm: s.Warm.Baseline, ColdStart: s.ColdStart.Baseline}, b.Before.RequestCount),
		Regressed: recoveryLatencyStartupWindow(api.DebugRouteLatencyStartupWindow{Warm: s.Warm.Current, ColdStart: s.ColdStart.Current}, b.Regressed.RequestCount),
	}
	out.assess()
	return out
}

func recoveryLatencyStartupWindow(window api.DebugRouteLatencyStartupWindow, count int64) *RecoveryLatencyStartupWindow {
	out := &RecoveryLatencyStartupWindow{DebugRouteLatencyStartupWindow: window}
	if count > 0 {
		out.ColdStartSharePct = new(100 * float64(window.ColdStart.RequestCount) / float64(count))
	}
	return out
}

func (s *RecoveryLatencyStartupBreakdown) assess() {
	switch {
	case s.Before == nil:
		s.Warm = RecoveryLatencyCohortVerdict{Verdict: "inconclusive", Reason: "baseline_unavailable"}
		s.ColdStart = s.Warm
	case s.Current == nil:
		s.Warm = RecoveryLatencyCohortVerdict{Verdict: "inconclusive", Reason: "post_change_unavailable"}
		s.ColdStart = s.Warm
	default:
		s.Warm = assessRecoveryLatencyCohort(s.Before.Warm, s.Current.Warm)
		s.ColdStart = assessRecoveryLatencyCohort(s.Before.ColdStart, s.Current.ColdStart)
	}
}

func assessRecoveryLatencyCohort(before, current api.DebugRouteLatencyCohortWindow) RecoveryLatencyCohortVerdict {
	if before.P95MS == nil || current.P95MS == nil {
		return RecoveryLatencyCohortVerdict{Verdict: "inconclusive", Reason: "insufficient_traffic"}
	}
	target := routeLatencyTarget(*before.P95MS)
	if *current.P95MS <= target {
		return RecoveryLatencyCohortVerdict{Verdict: "recovered", Reason: "p95_within_recovery_target", TargetP95MS: &target}
	}
	return RecoveryLatencyCohortVerdict{Verdict: "still_failing", Reason: "p95_above_recovery_target", TargetP95MS: &target}
}

func (o *RecoveryVerification) applyStartupGroup() {
	latency := o.Latency
	latency.RouteVerdict = o.Verdict
	if o.Reason == "route_access_denied" {
		return
	}
	o.Recovery, o.Traffic = nil, nil
	startup := latency.StartupBreakdown
	if startup == nil || startup.Before == nil {
		o.inconclusive("startup_baseline_unavailable", "The saved bundle has no startup-group baseline.")
		return
	}
	before, group := startup.Before.Warm, startup.Warm
	if o.StartupGroup == "cold-start" {
		before, group = startup.Before.ColdStart, startup.ColdStart
	}
	if before.P95MS == nil {
		o.inconclusive("insufficient_startup_baseline_traffic", fmt.Sprintf("The saved %s baseline has %d requests. Verification needs at least %d.",
			o.StartupGroup, before.RequestCount, startup.MinimumRequests))
		return
	}
	if o.Coverage != "observed_only" {
		return
	}
	if startup.Current == nil {
		o.inconclusive("startup_evidence_unavailable", fmt.Sprintf("Verified post-change %s measurements are unavailable.", o.StartupGroup))
		return
	}
	current := startup.Current.Warm
	if o.StartupGroup == "cold-start" {
		current = startup.Current.ColdStart
	}
	if current.P95MS == nil {
		o.Traffic = &recoveryTraffic{ObservedRequests: &current.RequestCount, MinimumRequests: startup.MinimumRequests}
		o.inconclusive("insufficient_traffic", fmt.Sprintf("The post-change window contains too few %s requests to verify recovery.", o.StartupGroup))
		return
	}
	o.Verdict, o.Reason = group.Verdict, group.Reason
	o.Summary = fmt.Sprintf("Post-change %s p95 is %d ms (recovery target ≤ %d ms).", o.StartupGroup, *current.P95MS, *group.TargetP95MS)
	if comparison := latency.RequestComparison; comparison != nil && comparison.Changes != nil && comparison.Changes.P95 != nil {
		change := comparison.Changes.P95
		o.Summary = fmt.Sprintf("%s p95 changed from %.0f to %.0f ms (%+.0f ms, recovery target ≤ %d ms).",
			o.StartupGroup, change.RegressedMS, change.CurrentMS, change.DeltaMS, *group.TargetP95MS)
	}
	if group.Sample != nil {
		o.Recovery = group.Sample.Inspect
	}
}
