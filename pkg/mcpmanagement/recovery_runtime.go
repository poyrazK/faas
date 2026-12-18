package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

// Save only verified counts. Per-instance identities, timings and memory
// measurements never become client-supplied correlation keys.
type RecoveryRuntimeSample struct {
	Code        string `json:"code"`
	SampleCount int    `json:"sample_count"`
	Matches     int    `json:"matches"`
	Instances   int    `json:"instances"`
}

func (s RecoveryRuntimeSample) valid(o recoveryObservation) bool {
	return (s.Code == "workload_oom" || s.Code == "liveness_teardown") &&
		len(o.ServingDeploymentIDs) == 1 && s.SampleCount >= 3 &&
		int64(s.SampleCount) == min(int64(api.DebugRouteFailureSampleLimit), o.ServerErrors) &&
		s.Matches > s.SampleCount/2 && s.Matches <= s.SampleCount && s.Instances >= 2 && s.Instances <= s.Matches
}

func runtimeRecoverySample(r *incidentRuntimeEvidence, o recoveryObservation) *RecoveryRuntimeSample {
	if r == nil || r.Status != "correlated" || r.TimedRequests != r.SampleCount {
		return nil
	}
	s := &RecoveryRuntimeSample{Code: r.Reason, SampleCount: r.SampleCount, Matches: r.OOMRequests, Instances: r.OOMInstances}
	if r.Reason == "liveness_teardown" {
		s.Matches, s.Instances = r.LivenessRequests, r.LivenessInstances
	}
	if !s.valid(o) {
		return nil
	}
	return s
}

type RecoveryRuntimeComparison struct {
	Status string                 `json:"status"`
	Reason string                 `json:"reason,omitempty"`
	Before RecoveryRuntimeSample  `json:"before"`
	After  *RecoveryRuntimeSample `json:"after,omitempty"`
	next   *Recovery
}

// An empty event list can also mean missing scheduler history. Only report a
// positive match after applying the same checks used by incident capture.
func (m *management) compareRuntime(ctx context.Context, out *RecoveryVerification, target incidentRequestScope, e api.DebugRouteRecoveryEvidence, s routeFailureSample) {
	c := out.runtimeComparison
	c.Status = "inconclusive"
	switch {
	case e.ServerErrors == 0:
		c.Status = "no_observed_5xx"
		return
	case len(e.ServingDeploymentIDs) != 1:
		c.Reason = "split_traffic"
		return
	case e.WindowEnd.Sub(e.WindowStart) != api.AppHealthMetricsWindow:
		c.Reason = "extended_window"
		return
	case len(e.RuntimeEvents) == 0:
		c.Reason = "runtime_evidence_unavailable"
		return
	}
	var pair *RouteRequestComparison
	if e.SuccessfulSample != nil {
		pair = m.captureRouteRequestComparison(ctx, target, e, routeFailureSamples(e), s.runtimePrimary)
	}
	r := correlateIncidentRuntime(target, e, s, pair)
	if r == nil {
		c.Reason = "runtime_evidence_unavailable"
		return
	}
	c.After = runtimeRecoverySample(r, *out.Current)
	if c.After == nil {
		c.Reason = r.Reason
		return
	}
	c.next = r.next
	c.Status = "observed_again"
	if c.After.Code != c.Before.Code {
		c.Status = "different_signal"
	}
}
