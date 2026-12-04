package mcpmanagement

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type recoveryLatencyBaseline struct {
	Selector         api.DebugRouteSelector                 `json:"selector"`
	BaselineBasis    string                                 `json:"baseline_basis"`
	Before           api.DebugRouteLatencyWindow            `json:"before"`
	Regressed        api.DebugRouteLatencyWindow            `json:"regressed"`
	StartupBreakdown *api.DebugRouteLatencyStartupBreakdown `json:"startup_breakdown,omitempty"`
	StartupGroup     string                                 `json:"startup_group,omitempty"`
	RequestSamples   *recoveryLatencyRequestSamples         `json:"request_samples,omitempty"`
}

// RecoveryLatencyVerification compares post-change p95 with the two recorded windows.
type RecoveryLatencyVerification struct {
	Before            api.DebugRouteLatencyWindow       `json:"before"`
	Regressed         api.DebugRouteLatencyWindow       `json:"regressed"`
	Current           *api.DebugRouteLatencyWindow      `json:"current,omitempty"`
	TargetP95MS       int                               `json:"target_p95_ms"`
	SampleStatus      string                            `json:"sample_status,omitempty"`
	Sample            *RouteLatencyRequest              `json:"sample,omitempty"`
	StartupBreakdown  *RecoveryLatencyStartupBreakdown  `json:"startup_breakdown,omitempty"`
	RouteVerdict      string                            `json:"route_verdict,omitempty"`
	RequestComparison *RecoveryLatencyRequestComparison `json:"request_comparison,omitempty"`
}

func routeLatencyTarget(beforeP95 int) int {
	// Measured latencies are whole milliseconds. This is the inclusive
	// upper bound compatible with discovery's strict >20% regression test.
	return int(int64(beforeP95) * 6 / 5)
}

func (b recoveryLatencyBaseline) valid(now time.Time) bool {
	if !validRouteLatencyComparison(b.Selector, b.BaselineBasis, b.Before, b.Regressed) ||
		b.Regressed.WindowEnd.After(api.DebugRouteRecoveryWindowEnd(now)) {
		return false
	}
	if b.StartupGroup == "" {
		return b.Before.P95MS > 0 && b.Regressed.P95MS > routeLatencyTarget(b.Before.P95MS)
	}
	s := b.StartupBreakdown
	if !api.ValidDebugRouteStartupGroup(b.StartupGroup) || !validLatencyStartupBreakdown(s, b.Before.RequestCount, b.Regressed.RequestCount) {
		return false
	}
	cohort := selectStartupCohort(b.StartupGroup, s.Warm, s.ColdStart)
	return assessRecoveryLatencyCohort(cohort.Baseline, cohort.Current).Verdict == "still_failing"
}

func captureLatencyRecoveryBaseline(bundle scopedIncidentBundle) *recoveryLatencyBaseline {
	r := bundle.Route
	if r.Verdict != "regressed" || r.Coverage != "observed_only" || bundle.RequestWindow == nil ||
		!bundle.RequestWindow.Start.Equal(r.Latency.Current.WindowStart) ||
		!bundle.RequestWindow.End.Equal(r.Latency.Current.WindowEnd) {
		return nil
	}
	baseline := &recoveryLatencyBaseline{Selector: r.Selector, BaselineBasis: r.Latency.BaselineBasis,
		Before: r.Latency.Baseline, Regressed: r.Latency.Current, StartupGroup: r.Latency.StartupGroup}
	if startup := r.Latency.StartupBreakdown; startup != nil {
		measurements := &api.DebugRouteLatencyStartupBreakdown{
			Warm: startup.Warm.DebugRouteLatencyCohort, ColdStart: startup.ColdStart.DebugRouteLatencyCohort,
		}
		if validLatencyStartupBreakdown(measurements, baseline.Before.RequestCount, baseline.Regressed.RequestCount) {
			baseline.StartupBreakdown = measurements
		}
	}
	if !baseline.valid(bundle.GeneratedAt) {
		return nil
	}
	if baseline.StartupGroup != "" {
		samples := &recoveryLatencyRequestSamples{Regressed: capturedRecoveryLatencySample(r.Latency.Sample, baseline.Regressed)}
		if comparison := r.Latency.BaselineComparison; comparison != nil &&
			comparison.BaselineDeploymentID == baseline.Before.DeploymentID && comparison.RegressedDeploymentID == baseline.Regressed.DeploymentID {
			samples.Before = capturedRecoveryLatencySample(comparison.Baseline, baseline.Before)
		}
		if samples.Before != nil || samples.Regressed != nil {
			baseline.RequestSamples = samples
		}
	}
	return baseline
}

func (m *management) assessLatencyRecovery(ctx context.Context, out *RecoveryVerification, baseline *recoveryLatencyBaseline,
	health api.AppHealthResponse, environment string, now time.Time) error {
	out.ServingDeploymentIDs = health.ServingDeploymentIDs
	if !m.requestReadAllowed(out.App, out.AppID) {
		out.inconclusive("route_access_denied", "Route verification requires per-app request diagnostic access.")
		return nil
	}
	if !health.Current(now) {
		out.inconclusive("stale_health", "The scoped health assessment has expired.")
		return nil
	}
	if len(health.ServingDeploymentIDs) > 1 {
		out.inconclusive(routeLatencyCoverageFailure("split_traffic"))
		return nil
	}
	if !validServingDeploymentIDs(health.ServingDeploymentIDs) {
		out.inconclusive("request_evidence_unavailable", "A serving release could not be confirmed for route latency.")
		return nil
	}
	if !out.validChange() {
		return nil
	}
	until := api.DebugRouteClientWindowEnd(now)
	if until.Add(-api.AppHealthMetricsWindow).Before(out.Change.At) {
		out.inconclusive("post_change_window_pending", "Wait for a full route request window after the recorded change.")
		return nil
	}
	options := api.DebugRouteRecoveryOptions{Signal: "latency", StartupGroup: out.StartupGroup}
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	evidence, err := m.client.GetAppDebugRouteRecoveryWithOptions(readCtx, out.App, environment, *out.Route, until, options)
	cancel()
	if recoveryReadBlocked(err) {
		return err
	}
	if err != nil {
		out.inconclusive("request_evidence_unavailable", "Post-change route latency evidence is unavailable.")
		out.keepLaterRetry(api.RetryAfterAt(err, time.Now()))
		return nil //nolint:nilerr // An advisory telemetry outage is part of the typed verification result.
	}
	if !routeEvidenceMatches(evidence, out.AppID, out.Scope, out.ProjectID, out.EnvironmentID,
		*out.Route, until, health.ServingDeploymentIDs) {
		out.inconclusive("route_evidence_unavailable", "Post-change route latency did not match the current scope and serving release.")
		return nil
	}
	if evidence.Coverage != "observed_only" || evidence.Reason != "" {
		out.inconclusive(routeLatencyCoverageFailure(evidence.Reason))
		return nil
	}
	if !validRecoveryLatencyMeasurement(evidence) {
		out.inconclusive("route_evidence_unavailable", "No verified post-change p95 measurement was available.")
		return nil
	}
	if out.sparseLatencyRecoveryTarget(evidence) {
		evidence, err = m.extendRouteRecoveryWindow(ctx, out, environment, evidence, options, out.checkLatencyRecoveryExtension)
		if err != nil {
			return err
		}
	}
	current := evidence.Latency
	out.CurrentWindow = &scopedIncidentWindow{Start: evidence.WindowStart, End: evidence.WindowEnd}
	out.Coverage = evidence.Coverage
	if current.RequestCount > 0 {
		out.Latency.Current = current
	}
	if startup := evidence.StartupBreakdown; startup != nil && validLatencyStartupWindow(*startup, current.RequestCount) {
		if out.Latency.StartupBreakdown == nil {
			out.Latency.StartupBreakdown = &RecoveryLatencyStartupBreakdown{MinimumRequests: api.RouteHealthMinLatencyRequests}
		}
		out.Latency.StartupBreakdown.Current = recoveryLatencyStartupWindow(*startup, current.RequestCount)
		out.Latency.StartupBreakdown.assess()
	}
	if current.RequestCount < api.RouteHealthMinLatencyRequests {
		out.Traffic = &recoveryTraffic{ObservedRequests: &current.RequestCount, MinimumRequests: api.RouteHealthMinLatencyRequests}
		out.inconclusive("insufficient_traffic", "The post-change window contains too few requests to verify latency recovery.")
		return nil
	}
	if out.Latency.Before.P95MS == 0 {
		out.inconclusive("route_latency_baseline_unavailable", "The route-wide baseline p95 was zero.")
	} else if current.P95MS <= out.Latency.TargetP95MS {
		out.Verdict, out.Reason = "recovered", "p95_within_recovery_target"
		out.Summary = fmt.Sprintf("Post-change p95 is at or below the %d ms recovery target.", out.Latency.TargetP95MS)
	} else {
		out.Verdict, out.Reason = "still_failing", "p95_above_recovery_target"
		if current.P95MS < out.Latency.Regressed.P95MS {
			out.Summary = fmt.Sprintf("Post-change p95 improved and remains above the %d ms recovery target.", out.Latency.TargetP95MS)
		} else {
			out.Summary = fmt.Sprintf("Post-change p95 remains above the %d ms recovery target.", out.Latency.TargetP95MS)
		}
	}
	m.attachRecoveryLatencySamples(ctx, out, baseline, *current, evidence)
	return nil
}

func validRecoveryLatencyMeasurement(evidence api.DebugRouteRecoveryEvidence) bool {
	current := evidence.Latency
	return current != nil && len(evidence.ServingDeploymentIDs) == 1 && current.DeploymentID == evidence.ServingDeploymentIDs[0] &&
		validRouteLatencyWindowForSpan(*current, evidence.WindowEnd.Sub(evidence.WindowStart)) &&
		current.WindowStart.Equal(evidence.WindowStart) && current.WindowEnd.Equal(evidence.WindowEnd) &&
		current.RequestCount == evidence.RequestCount && evidence.ServerErrors >= 0 && evidence.ServerErrors <= evidence.RequestCount
}

func (out *RecoveryVerification) sparseLatencyRecoveryTarget(evidence api.DebugRouteRecoveryEvidence) bool {
	if out.StartupGroup == "" {
		return evidence.RequestCount < api.RouteHealthMinLatencyRequests
	}
	saved, current := out.Latency.StartupBreakdown, evidence.StartupBreakdown
	if saved == nil || saved.Before == nil || current == nil || !validLatencyStartupWindow(*current, evidence.RequestCount) {
		return false
	}
	beforeGroup := latencyStartupWindowForGroup(saved.Before.DebugRouteLatencyStartupWindow, out.StartupGroup)
	return beforeGroup.P95MS != nil && latencyStartupWindowForGroup(*current, out.StartupGroup).RequestCount < api.RouteHealthMinLatencyRequests
}

func (out *RecoveryVerification) checkLatencyRecoveryExtension(extended, latest api.DebugRouteRecoveryEvidence) (bool, RecoveryWindowStopReason) {
	if !validRecoveryLatencyMeasurement(extended) ||
		(extended.StartupGroup != "" && extended.StartupGroup != out.StartupGroup) {
		return false, RecoveryWindowStopEvidenceMismatch
	}
	if out.StartupGroup == "" {
		return extended.RequestCount >= api.RouteHealthMinLatencyRequests, ""
	}
	next, prior := extended.StartupBreakdown, latest.StartupBreakdown
	if next == nil || !validLatencyStartupWindow(*next, extended.RequestCount) {
		return false, RecoveryWindowStopEvidenceUnavailable
	}
	if next.Warm.RequestCount < prior.Warm.RequestCount || next.ColdStart.RequestCount < prior.ColdStart.RequestCount {
		return false, RecoveryWindowStopInconsistentCounts
	}
	return latencyStartupWindowForGroup(*next, out.StartupGroup).RequestCount >= api.RouteHealthMinLatencyRequests, ""
}

func latencyStartupWindowForGroup(window api.DebugRouteLatencyStartupWindow, group string) api.DebugRouteLatencyCohortWindow {
	if group == "cold-start" {
		return window.ColdStart
	}
	return window.Warm
}

func (m *management) attachRecoveryLatencySamples(ctx context.Context, out *RecoveryVerification, baseline *recoveryLatencyBaseline,
	window api.DebugRouteLatencyWindow, evidence api.DebugRouteRecoveryEvidence) {
	target := incidentRequestScope{app: out.App, appID: out.AppID, scope: out.Scope,
		window: &scopedIncidentWindow{Start: window.WindowStart, End: window.WindowEnd}}
	ctx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	var comparison sync.WaitGroup
	if out.StartupGroup != "" {
		comparison.Go(func() {
			out.Latency.RequestComparison = m.compareRecoveryLatencyRequests(ctx, out, baseline, target, window, evidence)
		})
	}
	defer comparison.Wait()
	// The same request can represent the slow tail of both the route and one group.
	samples := make(map[api.DebugRouteLatencySample]*api.DebugRequestEvidenceResponse)
	read := func(sample *api.DebugRouteLatencySample, p95 int) (*api.DebugRequestEvidenceResponse, string) {
		if sample == nil {
			return nil, "no_retained_sample"
		}
		measured := window
		measured.P95MS = p95
		if !validSlowRouteSample(*sample, measured) {
			return nil, "unavailable"
		}
		retained, checked := samples[*sample]
		if !checked {
			ev, err := m.readRouteLatencySample(ctx, target, *out.Route, *sample)
			if err == nil {
				retained = &ev
			}
			samples[*sample] = retained
		}
		if retained == nil {
			return nil, "unavailable"
		}
		return retained, "available"
	}

	if out.Verdict == "still_failing" {
		ev, status := read(evidence.LatencySample, window.P95MS)
		out.Latency.SampleStatus = status
		if ev != nil {
			retained := projectRouteLatencyRequest(out.App, *evidence.LatencySample, *ev)
			out.Latency.Sample, out.Recovery = &retained, retained.Inspect
		}
	}
	startup := out.Latency.StartupBreakdown
	if startup == nil || startup.Current == nil {
		return
	}
	for _, group := range []struct {
		verdict *RecoveryLatencyCohortVerdict
		window  api.DebugRouteLatencyCohortWindow
		cold    bool
	}{{&startup.Warm, startup.Current.Warm, false}, {&startup.ColdStart, startup.Current.ColdStart, true}} {
		if group.verdict.Verdict != "still_failing" {
			continue
		}
		group.verdict.SampleStatus = "unavailable"
		if evidence.StartupSamples == nil {
			continue
		}
		sample := evidence.StartupSamples.Warm
		if group.cold {
			sample = evidence.StartupSamples.ColdStart
		}
		ev, status := read(sample, *group.window.P95MS)
		if ev != nil && ev.Request.ColdBoot != group.cold {
			continue
		}
		group.verdict.SampleStatus = status
		if ev != nil {
			retained := projectRouteLatencyRequest(out.App, *sample, *ev)
			group.verdict.Sample = &retained
			if group.cold {
				group.verdict.Wake = m.projectColdStartWake(out.App, *ev)
			}
		}
	}
}
