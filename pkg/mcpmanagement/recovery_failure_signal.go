package mcpmanagement

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
)

type recoveryFailureSignalBaseline struct {
	Code   string                      `json:"code"`
	Sample RecoveryFailureSignalSample `json:"sample"`
}

// RecoveryFailureSignalSample reports how often a signal was recorded among
// the distinct failed requests selected in one route window.
type RecoveryFailureSignalSample struct {
	SampleCount   int  `json:"sample_count"`
	ExaminedCount int  `json:"examined_count"`
	MatchingCount int  `json:"matching_count"`
	Incomplete    bool `json:"incomplete"`
}

// RecoveryFailureSignal is the optional sample comparison alongside the route verdict.
type RecoveryFailureSignal struct {
	Code           string                       `json:"code"`
	Label          string                       `json:"label"`
	Status         string                       `json:"status"`
	Summary        string                       `json:"summary"`
	Before         RecoveryFailureSignalSample  `json:"before"`
	After          *RecoveryFailureSignalSample `json:"after,omitempty"`
	Representative *Recovery                    `json:"representative,omitempty"`
	CurrentSignal  *RouteFailurePattern         `json:"current_signal,omitempty"`
}

func (s recoveryFailureSignalBaseline) valid(observation recoveryObservation) bool {
	sample := s.Sample
	expected := int(min(int64(api.DebugRouteFailureSampleLimit), observation.ServerErrors))
	return routeFailureLabels[s.Code] != "" && sample.MatchingCount > 0 &&
		sample.MatchingCount <= sample.ExaminedCount && sample.ExaminedCount <= sample.SampleCount && sample.SampleCount <= expected &&
		(sample.Incomplete || sample.ExaminedCount == expected)
}

func capturedRouteFailureSignal(route *RouteIncident, observation recoveryObservation) *recoveryFailureSignalBaseline {
	patterns := route.FailurePatterns
	if patterns == nil {
		return nil
	}
	makeBaseline := func(pattern RouteFailurePattern) *recoveryFailureSignalBaseline {
		s := recoveryFailureSignalBaseline{Code: pattern.Code, Sample: RecoveryFailureSignalSample{
			SampleCount: patterns.SampleCount, ExaminedCount: patterns.ExaminedCount,
			MatchingCount: pattern.RequestCount, Incomplete: patterns.Incomplete,
		}}
		if s.valid(observation) {
			return &s
		}
		return nil
	}
	if lead := route.InvestigationLead; lead != nil && lead.Code == "postgresql_driver_change" && lead.Signal != nil && lead.SampleCount == patterns.SampleCount {
		general := ""
		switch lead.Signal.Code {
		case "postgresql_timeout":
			general = "database_timeout"
		case "postgresql_error":
			general = "database_error"
		}
		for _, p := range patterns.Patterns {
			if general != "" && p.Code == general && p.RequestCount >= lead.Signal.RequestCount {
				if saved := makeBaseline(*lead.Signal); saved != nil {
					return saved
				}
			}
		}
	}
	// The route sampler orders the displayed patterns by observed count.
	for _, p := range patterns.Patterns {
		if saved := makeBaseline(p); saved != nil {
			return saved
		}
	}
	return nil
}

func (m *management) assessRecoverySamples(ctx context.Context, out *RecoveryVerification, evidence api.DebugRouteRecoveryEvidence, executionMode string) {
	signal := out.FailureSignal
	runtime := out.runtimeComparison != nil && out.Verdict != "inconclusive"
	if signal == nil && !runtime {
		return
	}
	// Reuse the same bounded set of reads for both comparisons.
	target := incidentRequestScope{app: out.App, appID: out.AppID, scope: out.Scope, executionMode: executionMode,
		window: &scopedIncidentWindow{Start: evidence.WindowStart, End: evidence.WindowEnd}}
	var samples routeFailureSample
	if evidence.ServerErrors > 0 && (signal != nil || len(evidence.RuntimeEvents) > 0) {
		var code string
		if signal != nil {
			code = signal.Code
		}
		samples = m.captureRouteFailurePatterns(ctx, target, evidence, routeFailureSamples(evidence), "", nil, code)
	}
	if runtime {
		m.compareRuntime(ctx, out, target, evidence, samples)
	}
	if signal == nil {
		return
	}
	if evidence.ServerErrors == 0 {
		signal.After = &RecoveryFailureSignalSample{Incomplete: evidence.RequestCount == 0}
		if evidence.RequestCount == 0 {
			signal.Status, signal.Summary = "incomplete_evidence", "The post-change route window has no observed traffic."
		} else {
			signal.Status, signal.Summary = "no_observed_5xx", "No 5xx were observed in the post-change route window."
		}
		return
	}
	patterns := samples.patterns
	signal.After = &RecoveryFailureSignalSample{SampleCount: patterns.SampleCount, ExaminedCount: patterns.ExaminedCount,
		Incomplete: patterns.Incomplete || samples.signalEvidenceMissing}
	if matched := samples.pattern(signal.Code); matched != nil && matched.RequestCount > 0 {
		signal.After.MatchingCount, signal.Representative = matched.RequestCount, matched.Representative
		signal.Status, signal.Summary = "observed_again", "The captured signal was recorded again in post-change samples."
		return
	}
	if len(patterns.Patterns) > 0 {
		signal.CurrentSignal = &patterns.Patterns[0]
	}
	if signal.After.Incomplete {
		signal.Status, signal.Summary = "incomplete_evidence", "Post-change samples have gaps in the evidence needed to compare this signal."
	} else {
		signal.Status, signal.Summary = "not_observed_in_sample", "None of the examined post-change failures recorded the captured signal."
	}
}

func hasTrackedSignalEvidence(e api.DebugRequestEvidenceResponse, code string) bool {
	switch code {
	case "database_timeout", "database_error", "dependency_timeout", "dependency_error", "postgresql_timeout", "postgresql_error":
		return len(e.Spans) != 0 && !e.SpansTruncated
	case "guest_handler_error", "guest_timeout", "guest_canceled":
		return projectRequestGuest(e.Request).Status == "observed"
	case "startup_failure":
		if !e.Request.ColdBoot {
			return true
		}
		if e.Request.WakeID == "" {
			return false
		}
		for _, event := range e.Timeline {
			if event.Phase != "wake" || event.Approximate {
				continue
			}
			switch event.Kind {
			case events.WakeBootCompleted, events.WakeBootFailed, events.WakeReadiness200:
				if at, err := time.Parse(time.RFC3339Nano, event.At); err == nil && !at.IsZero() {
					return true
				}
			}
		}
	}
	return false
}
