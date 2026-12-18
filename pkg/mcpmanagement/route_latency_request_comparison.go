package mcpmanagement

import (
	"context"
	"fmt"
	"math"

	"github.com/onebox-faas/faas/pkg/api"
)

// RouteLatencyRequestComparison pairs the retained slow sample with a verified faster 2xx.
type RouteLatencyRequestComparison struct {
	Status            string                        `json:"status"`
	Reason            string                        `json:"reason,omitempty"`
	Summary           string                        `json:"summary"`
	StartupMode       string                        `json:"startup_mode,omitempty"`
	Faster            *RouteLatencyRequest          `json:"faster,omitempty"`
	Dependency        *RouteLatencyDependencyTiming `json:"dependency,omitempty"`
	IncompleteTimings []string                      `json:"incomplete_timings,omitempty"`
}

type RouteLatencyDependencyTiming struct {
	group    routeDependencyIdentity
	Label    string  `json:"label"`
	SlowMS   float64 `json:"slow_ms"`
	FasterMS float64 `json:"faster_ms"`
}

// RouteLatencyBaselineComparison pairs the current slow request with one from the measured baseline window.
type RouteLatencyBaselineComparison struct {
	Status                string                                `json:"status"`
	Reason                string                                `json:"reason,omitempty"`
	Summary               string                                `json:"summary"`
	BaselineDeploymentID  string                                `json:"baseline_deployment_id"`
	RegressedDeploymentID string                                `json:"regressed_deployment_id"`
	Baseline              *RouteLatencyRequest                  `json:"baseline,omitempty"`
	Dependency            *RouteLatencyBaselineDependencyTiming `json:"dependency,omitempty"`
	IncompleteTimings     []string                              `json:"incomplete_timings,omitempty"`
}

type RouteLatencyBaselineDependencyTiming struct {
	group       routeDependencyIdentity
	Label       string  `json:"label"`
	BaselineMS  float64 `json:"baseline_ms"`
	RegressedMS float64 `json:"regressed_ms"`
}

func (m *management) compareRouteLatencyBaseline(ctx context.Context, target incidentRequestScope, route api.DebugRouteSelector,
	latency *RouteLatencyIncident, slow *api.DebugRequestEvidenceResponse, sample *api.DebugRouteLatencySample) *RouteLatencyBaselineComparison {
	out := &RouteLatencyBaselineComparison{Status: "unavailable", BaselineDeploymentID: latency.Baseline.DeploymentID,
		RegressedDeploymentID: latency.Current.DeploymentID}
	switch {
	case slow == nil:
		out.Reason, out.Summary = "current_request_unavailable", "A verified slow request from the regressed window was unavailable for comparison."
		return out
	case sample == nil:
		out.Reason = "no_baseline_request"
		out.Summary = fmt.Sprintf("No individual %s request near the baseline p95 was available in the baseline window.", latency.StartupGroup)
		return out
	}
	out.Reason, out.Summary = "baseline_request_unverified", "The baseline request could not be verified for the recorded route, release, window, and startup group."
	if !validRouteLatencySample(*sample, latency.Baseline) || sample.RequestID == slow.Request.ID {
		return out
	}
	target.window = &scopedIncidentWindow{Start: latency.Baseline.WindowStart, End: latency.Baseline.WindowEnd}
	ctx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	baseline, err := m.readRouteLatencySample(ctx, target, route, *sample)
	if err != nil || baseline.Request.ColdBoot != slow.Request.ColdBoot {
		return out
	}
	before := projectRouteLatencyRequest(target.app, *sample, baseline)
	out.Baseline = &before
	dep, incomplete := compareRouteLatencyTimings(latency.Sample, &before, *slow, baseline)
	out.IncompleteTimings = incomplete
	if dep != nil {
		out.Dependency = &RouteLatencyBaselineDependencyTiming{group: dep.group, Label: dep.Label, BaselineMS: dep.FasterMS, RegressedMS: dep.SlowMS}
	}
	out.Status, out.Reason, out.Summary = "available", "", "Recorded timings from the baseline and regressed requests."
	if len(incomplete) > 0 {
		out.Status, out.Reason, out.Summary = "partial", "timing_evidence_incomplete", "Some timings were unavailable or incomplete for the baseline and regressed requests."
	}
	return out
}

func (m *management) compareRouteLatencyRequests(ctx context.Context, target incidentRequestScope, route api.DebugRouteSelector,
	latency *RouteLatencyIncident, window api.DebugRouteLatencyWindow, slow api.DebugRequestEvidenceResponse, faster *api.DebugRouteLatencySample) *RouteLatencyRequestComparison {
	out := &RouteLatencyRequestComparison{Status: "unavailable"}
	if faster == nil {
		out.Reason, out.Summary = "no_matching_faster_request", "No faster retained 2xx was available with the same route, release, window, and cold-start status."
		return out
	}
	out.Reason, out.Summary = "faster_request_unverified", "The faster request could not be verified for the same route, release, window, and cold-start status."
	if !validRouteLatencySample(*faster, window) || faster.RequestID == slow.Request.ID ||
		faster.Status < 200 || faster.Status >= 300 || (latency.StartupGroup == "" && faster.LatencyMS == 0) || faster.LatencyMS >= window.P95MS {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	fast, err := m.readRouteLatencySample(ctx, target, route, *faster)
	if err != nil || fast.Request.ColdBoot != slow.Request.ColdBoot {
		return out
	}
	paired := projectRouteLatencyRequest(target.app, *faster, fast)
	out.Faster, out.StartupMode = &paired, "warm"
	if slow.Request.ColdBoot {
		out.StartupMode = "cold"
	}
	out.Dependency, out.IncompleteTimings = compareRouteLatencyTimings(latency.Sample, &paired, slow, fast)
	out.Status, out.Reason, out.Summary = "available", "", "Timings from two retained requests on the same release."
	if len(out.IncompleteTimings) > 0 {
		out.Status, out.Reason = "partial", "timing_evidence_incomplete"
		out.Summary = "Compared two retained requests on the same release. Some timings were unavailable or incomplete."
	}
	return out
}

func compareRouteLatencyTimings(current, paired *RouteLatencyRequest, currentEvidence, pairedEvidence api.DebugRequestEvidenceResponse) (*RouteLatencyDependencyTiming, []string) {
	var incomplete []string
	if currentEvidence.Request.ColdBoot && (current.StartupMS == nil || paired.StartupMS == nil) {
		incomplete = append(incomplete, "startup")
	}
	if current.GuestMS == nil || paired.GuestMS == nil {
		incomplete = append(incomplete, "guest_execution")
	}
	dep, incompleteDependency := compareRouteLatencyDependency(currentEvidence.Spans, pairedEvidence.Spans)
	if incompleteDependency || currentEvidence.SpansTruncated || pairedEvidence.SpansTruncated {
		incomplete = append(incomplete, "dependency")
	}
	return dep, incomplete
}

func compareRouteLatencyDependency(slowSpans, fastSpans []api.DebugTelemetrySpan) (*RouteLatencyDependencyTiming, bool) {
	slow, slowIncomplete := routeDependencyObservations(slowSpans)
	fast, fastIncomplete := routeDependencyObservations(fastSpans)
	var best *RouteLatencyDependencyTiming
	var bestDelta float64
	paired := 0
	for group, observed := range slow {
		other := fast[group]
		if other == nil || observed.MaxDurationMS <= 0 || other.MaxDurationMS <= 0 {
			continue
		}
		paired++
		label := routeDependencyLabels[group.kind]
		delta := math.Abs(observed.MaxDurationMS - other.MaxDurationMS)
		if best == nil || delta > bestDelta || delta == bestDelta &&
			(label < best.Label || label == best.Label && observed.MaxDurationMS > best.SlowMS) {
			best = &RouteLatencyDependencyTiming{group: group, Label: label, SlowMS: observed.MaxDurationMS, FasterMS: other.MaxDurationMS}
			bestDelta = delta
		} else if delta == bestDelta && label == best.Label && observed.MaxDurationMS == best.SlowMS {
			// The displayed numbers still agree, but no single dependency
			// group can be selected for time-based correlation.
			best.group = routeDependencyIdentity{}
		}
	}
	return best, slowIncomplete || fastIncomplete || paired == 0 || paired < len(slow) || paired < len(fast)
}
