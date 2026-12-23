package mcpmanagement

import (
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
)

// Individual request IDs and scheduler identities stay inside the bridge.
// Counts are per request and per instance, never per audit row.
type incidentRuntimeEvidence struct {
	Status            string `json:"status"`
	Reason            string `json:"reason"`
	SampleCount       int    `json:"sample_count"`
	TimedRequests     int    `json:"timed_requests"`
	OOMRequests       int    `json:"oom_requests"`
	OOMInstances      int    `json:"oom_instances"`
	LivenessRequests  int    `json:"liveness_requests"`
	LivenessInstances int    `json:"liveness_instances"`
	PeakMB            int    `json:"peak_mb,omitempty"`
	PlanMB            int    `json:"plan_mb,omitempty"`
	next              *Recovery
}

type incidentRuntimeRequest struct {
	request, deployment, instance string
	start, end                    time.Time
}

// Gateway request apps stamp telemetry at completion. Service requests
// record their start. Never guess a direction or treat a collapsed minute
// bucket as a precise timestamp, even if its count happens to be one.
func incidentRequestInterval(r api.DebugTelemetryRequestItem, mode string) (time.Time, time.Time, bool) {
	at, err := time.Parse(time.RFC3339Nano, r.ReceivedAt)
	if err != nil || at.IsZero() || at.Equal(at.Truncate(time.Minute)) ||
		r.LatencyMS <= 0 || r.LatencyMS > api.MCPRequestMinLatencyMaxMS {
		return time.Time{}, time.Time{}, false
	}
	d := time.Duration(r.LatencyMS) * time.Millisecond
	switch mode {
	case api.ExecutionModeRequest:
		return at.Add(-d), at, true
	case api.ExecutionModeService:
		return at, at.Add(d), true
	}
	return time.Time{}, time.Time{}, false
}

func runtimeRequest(r api.DebugTelemetryRequestItem, mode string) incidentRuntimeRequest {
	start, end, ok := incidentRequestInterval(r, mode)
	if !ok || r.Count != 1 || validateSegment(r.InstanceID, "instance_id") != nil {
		return incidentRuntimeRequest{}
	}
	return incidentRuntimeRequest{r.ID, r.DeploymentID, r.InstanceID, start, end}
}

func correlateIncidentRuntime(target incidentRequestScope, e api.DebugRouteRecoveryEvidence, s routeFailureSample, pair *RouteRequestComparison) *incidentRuntimeEvidence {
	if len(e.RuntimeEvents) == 0 || e.Coverage != "observed_only" || e.Reason != "" || e.AppID != target.appID ||
		e.Scope != target.scope || len(e.ServingDeploymentIDs) != 1 || e.WindowEnd.Sub(e.WindowStart) != api.AppHealthMetricsWindow ||
		target.window == nil || !e.WindowStart.Equal(target.window.Start) || !e.WindowEnd.Equal(target.window.End) {
		return nil
	}
	n := s.patterns.SampleCount
	p := &incidentRuntimeEvidence{Status: "inconclusive", Reason: "incomplete_sample", SampleCount: n}
	if n < 3 || n > api.DebugRouteFailureSampleLimit || int64(n) != min(int64(api.DebugRouteFailureSampleLimit), e.ServerErrors) ||
		len(e.FailureSamples) != n || s.patterns.ExaminedCount != n || len(s.runtimeRequests) != n {
		return p
	}
	deployment := e.ServingDeploymentIDs[0]
	valid := func(r incidentRuntimeRequest) bool {
		return r.deployment == deployment && r.instance != "" && r.start.Before(r.end) &&
			!r.start.Before(e.WindowStart) && !r.end.After(e.WindowEnd)
	}
	instances := map[string]bool{}
	for _, r := range s.runtimeRequests {
		if valid(r) {
			p.TimedRequests++
			instances[r.instance] = true
		}
	}
	if p.TimedRequests != n {
		return p
	}
	var control incidentRuntimeRequest
	if e.SuccessfulSample != nil {
		if pair == nil || pair.Successful == nil || !valid(pair.runtimeControl) {
			p.Reason = "control_unverified"
			return p
		}
		control = pair.runtimeControl
		instances[control.instance] = true
	}

	// A terminal event is irreversible for that instance. Conflicting
	// records or mismatched identities invalidate the entire optional read.
	p.Reason = "events_unverified"
	if len(e.RuntimeEvents) > api.DebugRouteFailureSampleLimit+1 {
		return p
	}
	byInstance := make(map[string]api.DebugRouteRuntimeEvent)
	for _, ev := range e.RuntimeEvents {
		if ev.AppID != e.AppID || ev.DeploymentID != deployment || !instances[ev.InstanceID] ||
			ev.At.Before(e.WindowStart) || !ev.At.Before(e.WindowEnd) ||
			(ev.Kind != events.InstanceWorkloadOOMFailed && ev.Kind != events.InstanceLivenessFailed) ||
			ev.PeakMB < 0 || ev.PlanMB < 0 {
			return p
		}
		if prev, ok := byInstance[ev.InstanceID]; ok && prev != ev {
			return p
		}
		byInstance[ev.InstanceID] = ev
	}

	oom, liveness := map[string]bool{}, map[string]bool{}
	for _, r := range s.runtimeRequests {
		ev, ok := byInstance[r.instance]
		if !ok || ev.At.Before(r.start) || !ev.At.Before(r.end) {
			continue
		}
		if p.next == nil {
			p.next = RequestEvidenceRecovery(target.app, r.request)
		}
		switch ev.Kind {
		case events.InstanceWorkloadOOMFailed:
			p.OOMRequests++
			oom[r.instance] = true
			// Report the peak and limit from one observation only.
			if ev.PeakMB > p.PeakMB && ev.PlanMB > 0 {
				p.PeakMB, p.PlanMB = ev.PeakMB, ev.PlanMB
			}
		case events.InstanceLivenessFailed:
			p.LivenessRequests++
			liveness[r.instance] = true
		}
	}
	p.OOMInstances, p.LivenessInstances = len(oom), len(liveness)
	switch {
	case p.OOMRequests+p.LivenessRequests == 0:
		p.Reason = "no_request_overlap"
	case p.OOMRequests > 0 && p.LivenessRequests > 0:
		p.Reason = "competing_signals"
	case max(p.OOMRequests, p.LivenessRequests) <= n/2:
		p.Reason = "insufficient_overlap"
	case max(len(oom), len(liveness)) < 2:
		p.Reason = "single_instance"
	case p.OOMRequests > 0:
		p.Status, p.Reason = "correlated", "workload_oom"
	default:
		p.Status, p.Reason = "correlated", "liveness_teardown"
	}
	if ev, ok := byInstance[control.instance]; ok && ev.At.Before(control.end) {
		p.Status, p.Reason = "inconclusive", "successful_control"
	}
	return p
}

func (d *incidentDiagnosis) assessRuntime(route *RouteIncident) {
	p := route.Runtime
	d.Evidence = append(d.Evidence, "/route/runtime")
	if route.Postgres == nil {
		d.Evidence = append(d.Evidence, "/request_window")
	}
	if p.Status != "correlated" {
		switch p.Reason {
		case "successful_control":
			d.Evidence = append(d.Evidence, "/route/request_comparison")
			d.Counterevidence = append(d.Counterevidence, "A matched successful request completed on the same instance at or after the recorded teardown.")
		case "competing_signals":
			d.Counterevidence = append(d.Counterevidence, "Both out-of-memory kills and liveness failures overlapped sampled requests. The observations do not isolate a single cause.")
		case "single_instance":
			d.Limitations = append(d.Limitations, "Several requests shared one instance loss. This does not establish a recurring runtime failure.")
		case "no_request_overlap", "insufficient_overlap":
			d.Counterevidence = append(d.Counterevidence, "Instance events did not overlap a majority of sampled failures on their serving instances.")
		default:
			d.Limitations = append(d.Limitations, "Instance identities or request timings could not be verified for the complete sample.")
		}
		return
	}

	summary := fmt.Sprintf("Liveness checks led to teardown on %d instances during %d of %d sampled failures. Inspect a matched request and check probe behavior.", p.LivenessInstances, p.LivenessRequests, p.SampleCount)
	if p.Reason == "workload_oom" {
		summary = fmt.Sprintf("Out-of-memory kills on %d instances overlapped %d of %d sampled failures.", p.OOMInstances, p.OOMRequests, p.SampleCount)
		if p.PeakMB > 0 {
			summary += fmt.Sprintf(" Peak %d MB, limit %d MB.", p.PeakMB, p.PlanMB)
		}
		summary += " Check the matched request and RAM use before scaling."
	}
	if route.Postgres != nil && route.Postgres.Status == "correlated" {
		d.Counterevidence = append(d.Counterevidence, summary)
		d.Limitations = append(d.Limitations, "Both database and runtime evidence overlap failures. Their causal order is unknown.")
		return
	}
	if d.Hypothesis != "" {
		d.Limitations = append(d.Limitations, "The request investigation lead also identified a possible contributor. Check both signals.")
	}
	d.Status, d.Hypothesis, d.Confidence, d.Summary = "hypothesis", p.Reason, "moderate", summary
	d.Limitations = append(d.Limitations, "Timing cannot identify the triggering workload or confirm replacement readiness.")
	if p.next != nil {
		d.Next = p.next
	}
}
