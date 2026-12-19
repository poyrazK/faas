package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

// RecoveryEffectiveness is a comparison of the incident and post-change
// windows. The existing verdict still grades the selected threshold.
type RecoveryEffectiveness struct {
	Status         string                     `json:"status"`
	Measurement    *RecoveryMeasurement       `json:"measurement,omitempty"`
	RepeatedSignal string                     `json:"repeated_signal,omitempty"`
	Recurrence     *RecoveryRecurrence        `json:"recurrence,omitempty"`
	Runtime        *RecoveryRuntimeComparison `json:"runtime,omitempty"`
	OtherFailures  []RecoveryLatencyFailure   `json:"other_failures,omitempty"`
	Investigate    *Recovery                  `json:"investigate,omitempty"`
}

type RecoveryMeasurement struct {
	Metric       string  `json:"metric"`
	StartupGroup string  `json:"startup_group,omitempty"`
	Before       float64 `json:"before"`
	After        float64 `json:"after"`
	Delta        float64 `json:"delta"`
}

// A secondary population must have sufficient traffic in all three windows.
type RecoveryLatencyFailure struct {
	Population string `json:"population"`
	Status     string `json:"status"`
	BeforeMS   int    `json:"before_ms"`
	AfterMS    int    `json:"after_ms"`
	TargetMS   int    `json:"target_ms"`
}

// Build the comparison only after serving identity, request consent and any
// rollback history have been checked again. Pending reads retain the original
// retry guidance and never publish a provisional improvement.
func (m *management) recoveryEffectiveness(ctx context.Context, a appArgs, out *RecoveryVerification) *RecoveryEffectiveness {
	e := &RecoveryEffectiveness{Status: "inconclusive"}
	if out.Change == nil || (out.Verdict != "recovered" && out.Verdict != "still_failing") {
		return e
	}
	e.Recurrence = out.recurrence
	if out.Latency != nil {
		e.compareLatency(out.Latency, out.StartupGroup)
	} else if out.Current != nil && out.Current.ErrorRatePct != nil && out.Baseline.ErrorRatePct != nil {
		e.Measurement = &RecoveryMeasurement{Metric: "http_5xx_rate_pct", Before: *out.Baseline.ErrorRatePct, After: *out.Current.ErrorRatePct}
		e.Runtime = out.runtimeComparison
		if signal := out.FailureSignal; signal != nil && signal.Status == "observed_again" {
			e.RepeatedSignal = signal.Code
		}
	}
	value := e.Measurement
	if value == nil {
		return e
	}
	value.Delta = value.After - value.Before
	switch {
	case out.Verdict == "recovered":
		e.Status = "recovered"
		if e.RepeatedSignal != "" || len(e.OtherFailures) > 0 || e.Runtime != nil && e.Runtime.After != nil {
			e.Status = "partial_recovery"
		}
	case value.Delta < 0:
		e.Status = "partial_recovery"
	case value.Delta > 0:
		e.Status = "regressed"
	default:
		e.Status = "unchanged"
	}
	if e.Status != "recovered" && m.requestReadAllowed(out.App, out.AppID) {
		e.Investigate = m.recoveryInvestigation(ctx, a, out, e)
	}
	return e
}

func (e *RecoveryEffectiveness) compareLatency(l *RecoveryLatencyVerification, selected string) {
	if l.Current == nil {
		return
	}
	compare := func(group string, before, after, target int) {
		if group == selected {
			e.Measurement = &RecoveryMeasurement{Metric: "p95_ms", StartupGroup: group, Before: float64(before), After: float64(after)}
			return
		}
		if after <= target {
			return
		}
		status := "persisting"
		if before <= target {
			status = "new_regression"
		}
		if group == "" {
			group = "route"
		}
		e.OtherFailures = append(e.OtherFailures, RecoveryLatencyFailure{Population: group, Status: status, BeforeMS: before, AfterMS: after, TargetMS: target})
	}
	if l.Before.P95MS > 0 {
		compare("", l.Regressed.P95MS, l.Current.P95MS, l.TargetP95MS)
	}
	s := l.StartupBreakdown
	if s == nil || s.Before == nil || s.Regressed == nil || s.Current == nil {
		return
	}
	cohort := func(group string, incident, current api.DebugRouteLatencyCohortWindow, verdict RecoveryLatencyCohortVerdict) {
		if incident.P95MS != nil && current.P95MS != nil && verdict.TargetP95MS != nil {
			compare(group, *incident.P95MS, *current.P95MS, *verdict.TargetP95MS)
		}
	}
	cohort("warm", s.Regressed.Warm, s.Current.Warm, s.Warm)
	cohort("cold-start", s.Regressed.ColdStart, s.Current.ColdStart, s.ColdStart)
}

// Prefer the exact retained observation. If it is missing, recapture only
// the affected population using a fresh window on the same scope.
func (m *management) recoveryInvestigation(ctx context.Context, a appArgs, out *RecoveryVerification, e *RecoveryEffectiveness) *Recovery {
	allowed := func(tool string) bool {
		return m.toolNames[tool] && !m.toolWrites[tool] && m.toolListedForContext(ctx, tool)
	}
	next := out.Recovery
	group := out.StartupGroup
	if out.Verdict == "recovered" && len(e.OtherFailures) > 0 {
		group = e.OtherFailures[0].Population
		next = nil
		if group == "route" {
			group = ""
		} else if s := out.Latency.StartupBreakdown; s != nil {
			cohort := s.Warm
			if group == "cold-start" {
				cohort = s.ColdStart
			}
			if cohort.Wake != nil {
				next = cohort.Wake.Timeline
			}
			if next == nil && cohort.Sample != nil {
				next = cohort.Sample.Inspect
			}
		}
	}
	if e.RepeatedSignal != "" {
		next = out.FailureSignal.Representative
	}
	if e.Runtime != nil && e.Runtime.next != nil {
		next = e.Runtime.next
	}
	if next != nil && next.Action == "inspect" && (next.Tool == "gregale_get_request_evidence" || next.Tool == "gregale_get_wake_timeline") && allowed(next.Tool) {
		return next
	}
	const bundle = "gregale_get_scoped_incident_bundle"
	if !allowed(bundle) {
		return nil
	}
	args := incidentScopeArguments(a)
	if out.Route != nil {
		args["route"] = out.Route.Method + " " + out.Route.Path
		if out.Latency != nil {
			args["signal"] = "latency"
			if group != "" {
				args["startup_group"] = group
			}
		}
	}
	return &Recovery{Action: "inspect", Tool: bundle, Arguments: args}
}
