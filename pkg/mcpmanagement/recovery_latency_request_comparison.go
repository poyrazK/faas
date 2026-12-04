package mcpmanagement

import (
	"context"
	"math"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
)

type recoveryLatencyRequestSamples struct {
	Before    *api.DebugRouteLatencySample `json:"before,omitempty"`
	Regressed *api.DebugRouteLatencySample `json:"regressed,omitempty"`
}

// RecoveryLatencyRequestComparison shows retained request timings in the three recovery windows.
type RecoveryLatencyRequestComparison struct {
	StartupGroup string                         `json:"startup_group"`
	Before       RecoveryLatencyRequestEvidence `json:"before"`
	Regressed    RecoveryLatencyRequestEvidence `json:"regressed"`
	Current      RecoveryLatencyRequestEvidence `json:"current"`
	Changes      *RecoveryLatencyRequestChanges `json:"changes,omitempty"`
}

type RecoveryLatencyRequestEvidence struct {
	Status string               `json:"status"`
	Sample *RouteLatencyRequest `json:"sample,omitempty"`
}

// RecoveryLatencyRequestChanges compares the regressed and post-change windows.
type RecoveryLatencyRequestChanges struct {
	P95                *RecoveryLatencyTimingChange     `json:"p95,omitempty"`
	TargetP95MS        int                              `json:"target_p95_ms"`
	TotalLatency       *RecoveryLatencyTimingChange     `json:"total_latency,omitempty"`
	Startup            *RecoveryLatencyTimingChange     `json:"startup,omitempty"`
	GuestExecution     *RecoveryLatencyTimingChange     `json:"guest_execution,omitempty"`
	Dependency         *RecoveryLatencyDependencyChange `json:"dependency,omitempty"`
	UnavailableTimings []string                         `json:"unavailable_timings,omitempty"`
	Highlight          *RecoveryLatencyTimingHighlight  `json:"highlight,omitempty"`
}

type RecoveryLatencyTimingChange struct {
	RegressedMS float64 `json:"regressed_ms"`
	CurrentMS   float64 `json:"current_ms"`
	DeltaMS     float64 `json:"delta_ms"`
}

type RecoveryLatencyDependencyChange struct {
	Label string `json:"label"`
	RecoveryLatencyTimingChange
}

type RecoveryLatencyTimingHighlight struct {
	Metric  string    `json:"metric"`
	Window  string    `json:"window"`
	Inspect *Recovery `json:"inspect"`
}

func capturedRecoveryLatencySample(request *RouteLatencyRequest, window api.DebugRouteLatencyWindow) *api.DebugRouteLatencySample {
	if request == nil || request.Inspect == nil || request.Inspect.Tool != "gregale_get_request_evidence" {
		return nil
	}
	id, _ := request.Inspect.Arguments["request_id"].(string)
	sample := &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
		RequestID: id, DeploymentID: window.DeploymentID, Status: request.HTTPStatus, ReceivedAt: request.ReceivedAt,
	}, LatencyMS: request.RetainedLatencyMS}
	if !validRouteLatencySample(*sample, window) {
		return nil
	}
	return sample
}

func (m *management) compareRecoveryLatencyRequests(ctx context.Context, out *RecoveryVerification, baseline *recoveryLatencyBaseline,
	target incidentRequestScope, window api.DebugRouteLatencyWindow, measured api.DebugRouteRecoveryEvidence) *RecoveryLatencyRequestComparison {
	group, startup := out.StartupGroup, out.Latency.StartupBreakdown
	if startup == nil || startup.Before == nil || startup.Current == nil {
		return nil
	}
	before, current := startup.Before.Warm, startup.Current.Warm
	if group == "cold-start" {
		before, current = startup.Before.ColdStart, startup.Current.ColdStart
	}
	if before.P95MS == nil || current.P95MS == nil {
		return nil
	}
	comparison := &RecoveryLatencyRequestComparison{StartupGroup: group,
		Before: RecoveryLatencyRequestEvidence{Status: "not_captured"}, Regressed: RecoveryLatencyRequestEvidence{Status: "not_captured"},
		Current: RecoveryLatencyRequestEvidence{Status: "unavailable"}}
	var saved recoveryLatencyRequestSamples
	if baseline.StartupGroup == group && baseline.RequestSamples != nil {
		saved = *baseline.RequestSamples
	}
	var postChange *api.DebugRouteLatencySample
	if measured.StartupGroup == group {
		comparison.Current.Status = "no_retained_sample"
		postChange = measured.StartupComparisonSample
	}
	var regressedSpans, currentSpans []api.DebugTelemetrySpan
	var reads sync.WaitGroup
	for _, phase := range []struct {
		result *RecoveryLatencyRequestEvidence
		sample *api.DebugRouteLatencySample
		window api.DebugRouteLatencyWindow
		spans  *[]api.DebugTelemetrySpan
	}{
		{&comparison.Before, saved.Before, baseline.Before, nil},
		{&comparison.Regressed, saved.Regressed, baseline.Regressed, &regressedSpans},
		{&comparison.Current, postChange, window, &currentSpans},
	} {
		if phase.sample == nil {
			continue
		}
		phase.result.Status = "unavailable"
		if !validRouteLatencySample(*phase.sample, phase.window) {
			continue
		}
		reads.Go(func() {
			scope := target
			scope.window = &scopedIncidentWindow{Start: phase.window.WindowStart, End: phase.window.WindowEnd}
			ev, err := m.readRouteLatencySample(ctx, scope, *out.Route, *phase.sample)
			if err == nil && ev.Request.ColdBoot == (group == "cold-start") {
				projected := projectRouteLatencyRequest(scope.app, *phase.sample, ev)
				phase.result.Sample, phase.result.Status = &projected, "available"
				if phase.spans != nil && !ev.SpansTruncated {
					*phase.spans = ev.Spans
				}
			}
		})
	}
	reads.Wait()

	changes := recoveryLatencyTimingChanges(comparison, regressedSpans, currentSpans)
	changes.TargetP95MS = routeLatencyTarget(*before.P95MS)
	if startup.Regressed != nil {
		regressed := startup.Regressed.Warm
		if group == "cold-start" {
			regressed = startup.Regressed.ColdStart
		}
		changes.P95 = recordedTimingChange(regressed.P95MS, current.P95MS)
	}
	comparison.Changes = changes
	return comparison
}

func recordedTimingChange[T int | int64 | float64](regressed, current *T) *RecoveryLatencyTimingChange {
	if regressed == nil || current == nil {
		return nil
	}
	return &RecoveryLatencyTimingChange{
		RegressedMS: float64(*regressed), CurrentMS: float64(*current), DeltaMS: float64(*current) - float64(*regressed),
	}
}

func recoveryLatencyTimingChanges(comparison *RecoveryLatencyRequestComparison, regressedSpans, currentSpans []api.DebugTelemetrySpan) *RecoveryLatencyRequestChanges {
	out := &RecoveryLatencyRequestChanges{}
	regressed, current := comparison.Regressed.Sample, comparison.Current.Sample
	var dependency *RecoveryLatencyTimingChange
	if regressed != nil && current != nil {
		out.TotalLatency = recordedTimingChange(&regressed.RetainedLatencyMS, &current.RetainedLatencyMS)
		out.Startup = recordedTimingChange(regressed.StartupMS, current.StartupMS)
		out.GuestExecution = recordedTimingChange(regressed.GuestMS, current.GuestMS)
		if len(regressedSpans) > 0 && len(currentSpans) > 0 {
			if matched, _ := compareRouteLatencyDependency(regressedSpans, currentSpans); matched != nil {
				dependency = recordedTimingChange(&matched.SlowMS, &matched.FasterMS)
				out.Dependency = &RecoveryLatencyDependencyChange{Label: matched.Label, RecoveryLatencyTimingChange: *dependency}
			}
		}
	}

	metric, largest := "", 0.0
	for _, candidate := range []struct {
		metric string
		change *RecoveryLatencyTimingChange
	}{
		{"startup", out.Startup}, {"guest_execution", out.GuestExecution}, {"dependency", dependency},
	} {
		if candidate.change == nil {
			if candidate.metric != "startup" || comparison.StartupGroup == "cold-start" {
				out.UnavailableTimings = append(out.UnavailableTimings, candidate.metric)
			}
			continue
		}
		if magnitude := math.Abs(candidate.change.DeltaMS); magnitude > math.Abs(largest) {
			metric, largest = candidate.metric, candidate.change.DeltaMS
		}
	}
	if out.TotalLatency == nil {
		out.UnavailableTimings = append(out.UnavailableTimings, "total_latency")
	} else if metric == "" && out.TotalLatency.DeltaMS != 0 {
		metric, largest = "total_latency", out.TotalLatency.DeltaMS
	}
	if largest < 0 {
		out.Highlight = &RecoveryLatencyTimingHighlight{Metric: metric, Window: "regressed", Inspect: regressed.Inspect}
	} else if largest > 0 {
		out.Highlight = &RecoveryLatencyTimingHighlight{Metric: metric, Window: "current", Inspect: current.Inspect}
	}
	return out
}
