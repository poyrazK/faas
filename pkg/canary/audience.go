package canary

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// audienceStageReady judges a customer stage whose set time has passed
// (ADR-20261224150000). It advances on real requests from the chosen
// customers only: synthetic probes and the low-traffic rule, which end an
// ordinary quiet stage, would let the release leave the stage before any of
// them had used it. Until then the stage holds; the stuck-rollout guard aborts
// it at its deadline.
func (p *Progression) audienceStageReady(ctx context.Context, row CanaryRow, decision CircuitBreakerDecision, o CircuitBreakerObservation, gates []api.ReleaseGateResult, since, now time.Time, stats *Stats) (bool, *api.RolloutDecision) {
	if o.Candidate.Requests >= api.CanaryAudienceMinRequests &&
		(decision.Action == CircuitBreakerAdvance || audienceEvidenceClean(decision, o)) {
		summary := fmt.Sprintf("chosen customers sent %d requests with %d server errors", o.Candidate.Requests, o.Candidate.ServerErrors)
		record := rolloutDecisionRecord(row, api.RolloutRuleAdvanceHealthy, summary, &o, since, now)
		record.Gates = gates
		return true, &record
	}
	rule, summary := circuitBreakerHoldEvent(decision.Reason), decision.Reason
	if o.Candidate.Requests < api.CanaryAudienceMinRequests {
		rule = api.RolloutRuleHoldInsufficient
		summary = fmt.Sprintf("waiting for the chosen customers: %d of %d requests", o.Candidate.Requests, api.CanaryAudienceMinRequests)
	}
	stats.SkippedCircuitBreaker++
	p.recordCircuitBreakerEvent(rule)
	p.recordHold(ctx, row, rolloutDecisionRecord(row, rule, summary, &o, since, now))
	return false, nil
}

// audienceEvidenceClean reports whether the audience's own traffic is enough
// when the serving release is too quiet to compare with: 5xx below the
// breaker's floor, and readable, clean OOM and liveness signals.
func audienceEvidenceClean(d CircuitBreakerDecision, o CircuitBreakerObservation) bool {
	if !strings.HasPrefix(d.Reason, "insufficient request samples") &&
		!strings.HasPrefix(d.Reason, "insufficient CPU/request samples") {
		return false
	}
	return 100*float64(o.Candidate.ServerErrors) < circuitBreakerErrorRateFloorPct*float64(o.Candidate.Requests) && quietSignalsClean(o)
}
