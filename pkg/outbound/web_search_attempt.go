package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/api"
)

const searchCleanup = api.AgentSearchCleanupMillis * time.Millisecond

// Preparation, admission and the complete response share one absolute
// deadline. Reserve a small part of it for accounting after cancellation.
func searchWorkContext(ctx context.Context, started time.Time) (context.Context, context.CancelFunc) {
	return context.WithDeadline(ctx, started.Add(api.AgentSearchTimeoutSec*time.Second-searchCleanup))
}

type searchResult struct {
	outcome string
	text    string
	count   int
	circuit CircuitBreakerOutcome
	retryAt time.Time
}

// Only a provider response can authorize fallback or start a new cooldown.
// A local refusal may suggest a delay but must never extend that cooldown.
func (r searchResult) providerTransient() bool {
	return r.outcome == "transient" || r.outcome == "provider_rate_limit"
}

// Keep an absolute deadline so cleanup and a fallback consume the same delay.
func searchRetryAt(delay time.Duration) time.Time {
	if delay <= 0 {
		return time.Time{}
	}
	return time.Now().Add(delay)
}

// Return only a gateway-defined reason and a rounded delay, never raw
// provider headers or response text. Omit the delay when none was given.
func (r searchResult) retryMessage(fallback string) string {
	msg := fmt.Sprintf(`{"error":"web_search","reason":%q`, r.outcome)
	if delay := time.Until(r.retryAt); delay > 0 {
		msg += `,"retry_after_seconds":` + retryAfterSeconds(delay)
	}
	if fallback != "" {
		msg += fmt.Sprintf(`,"fallback_reason":%q`, fallback)
	}
	return msg + "}"
}

func (w *WebSearch) attempt(parent context.Context, cr capabilityRun, p *agentsearch.Policy, q agentsearch.Query, r searchRequest) searchResult {
	ctx, cancel := searchWorkContext(parent, r.started)
	defer cancel()
	i := r.integration
	d, err := w.handler.Backend.Admit(ctx, AdmissionSpec{IntegrationID: i.ID, AgentRun: true, RequireDailyLimit: true,
		RatePerSecond: i.RatePerSecond, Burst: i.Burst, MaxInFlight: i.MaxInFlight, DailyRequestLimit: i.DailyRequestLimit,
		LeaseTTL: i.RequestTimeout, PolicyRevision: i.PolicyRevision,
		CircuitBreakerFailureThreshold: i.CircuitBreakerFailureThreshold, CircuitBreakerOpenSeconds: i.CircuitBreakerOpenSeconds,
		// Admission resets shared retry-budget state when this differs from
		// the stored policy; ordinary traffic on the integration relies on it.
		RetryBudgetPerMinute: i.RetryBudgetPerMinute})
	var result searchResult
	switch {
	case err != nil:
		result.outcome = "unavailable"
	case d.Reason == ReasonMissingDailyLimit:
		result.outcome = "configuration"
	case !d.Granted:
		result = searchResult{outcome: "limit", retryAt: searchRetryAt(d.RetryAfter)}
		switch d.Reason {
		case ReasonRate, ReasonConcurrency, ReasonDailyLimit:
			result.outcome = d.Reason
		}
	default:
		result = w.send(ctx, cr, r, d, p, q.Limit)
	}
	if err := w.finishAttempt(parent, cr.run, r, d, result, r.binding != p.Binding); err != nil {
		// A failed audit write must be visible and must not trigger fallback.
		result = searchResult{outcome: "audit_error"}
	}
	w.seconds.WithLabelValues(r.binding.Provider, result.outcome).Observe(time.Since(r.started).Seconds())
	return result
}

func (w *WebSearch) send(ctx context.Context, cr capabilityRun, r searchRequest, d Decision, p *agentsearch.Policy, limit int) searchResult {
	h, i := w.handler, r.integration
	// Account for commit and delivery of the grant. The memory backend may
	// use a simulated clock, so translate its remaining lease into local time.
	deadline := d.LeaseDeadline
	if clock, ok := h.Backend.(interface{ leaseNow() time.Time }); ok {
		deadline = time.Now().Add(deadline.Sub(clock.leaseNow()))
	}
	if !time.Now().Before(deadline) {
		return searchResult{outcome: "lease_expired"}
	}
	ctx, stop := context.WithDeadline(ctx, deadline)
	defer stop()
	unavailable := searchResult{outcome: "unavailable"}
	if cooldown, ok := h.Backend.(ProviderCooldownBackend); ok {
		gate := d.ProviderGate
		if gate == nil {
			// A policy change may reset the cooldown. Validate the prepared
			// binding before touching that shared state, then again at dispatch.
			if err := w.checkBinding(ctx, cr, r); err != nil {
				return searchDispatchFailure(err)
			}
			g, err := cooldown.AllowProviderRequest(ctx, i.ID, i.PolicyRevision)
			if err != nil {
				return unavailable
			}
			gate = &g
		}
		if !gate.Allowed {
			return searchResult{outcome: ReasonProviderCooldown, retryAt: searchRetryAt(gate.RetryAfter)}
		}
	}
	if d.CircuitBreakerFailureThreshold > 0 {
		circuit, ok := h.Backend.(CircuitBreakerBackend)
		if !ok {
			return unavailable
		}
		if !d.CircuitClosed {
			gate, err := circuit.AllowCircuit(ctx, i.ID, d.LeaseID, d.CircuitBreakerFailureThreshold, d.CircuitBreakerOpenSeconds)
			if err != nil {
				return unavailable
			}
			if !gate.Allowed {
				return searchResult{outcome: ReasonCircuitOpen, retryAt: searchRetryAt(gate.RetryAfter)}
			}
		}
	}
	if err := w.checkBinding(ctx, cr, r); err != nil {
		return searchDispatchFailure(err)
	}
	if err := w.checkRun(ctx, cr); err != nil {
		return searchDispatchFailure(err)
	}
	if !time.Now().Before(deadline) {
		return searchResult{outcome: "lease_expired", circuit: CircuitOutcomeNeutral}
	}
	resp, err := h.Client.Do(r.req.WithContext(ctx))
	result := searchResult{outcome: "unavailable", circuit: outboundCircuitOutcome(resp, err)}
	if err != nil {
		return result
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		now := time.Now()
		if delay, valid := parseRetryAfter(resp.Header.Get("Retry-After"), now); valid {
			result.retryAt = now.Add(delay)
		}
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		result.outcome = "provider_rate_limit"
	case resp.StatusCode >= 500 && resp.StatusCode < 600:
		result.outcome = "transient"
	case resp.StatusCode != http.StatusOK:
		result.outcome = "rejected"
	default:
		// A 200 with a broken or unusable body isn't a successful probe.
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, api.AgentSearchMaxResponseBytes+1))
		if readErr == nil && ctx.Err() == nil {
			out, parseErr := p.Normalize(r.binding.Provider, limit, data, r.auth)
			if parseErr == nil {
				if text, err := json.Marshal(out); err == nil && ctx.Err() == nil {
					result.outcome, result.text, result.count = "ok", string(text), out.ResultCount
					if out.Partial {
						result.outcome, result.circuit = "partial", CircuitOutcomeNeutral
					}
					return result
				}
			}
		}
		result.outcome, result.circuit = "invalid", CircuitOutcomeFailure
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(readErr, context.Canceled) {
			result.circuit = CircuitOutcomeNeutral
		}
	}
	return result
}

func searchDispatchFailure(err error) searchResult {
	result := searchResult{outcome: "unavailable", circuit: CircuitOutcomeNeutral}
	switch {
	case errors.Is(err, ErrUnauthorized):
		result.outcome = "not_authorized"
	case errors.Is(err, errCapabilityConfiguration):
		result.outcome = "configuration"
	}
	return result
}

// Each write gets its own deadline within the shared cleanup window. A
// stalled circuit update must leave time for cooldown, release and audit.
func (w *WebSearch) finishAttempt(parent context.Context, run AgentRunIdentity, r searchRequest, d Decision, result searchResult, fallback bool) error {
	now := time.Now()
	end := r.started.Add(api.AgentSearchTimeoutSec * time.Second)
	if sooner := now.Add(searchCleanup); sooner.Before(end) {
		end = sooner
	}
	// An attempt that overran its window still needs time to release the
	// lease and write the audit row; never start cleanup already expired.
	if floor := now.Add(searchCleanup / 2); end.Before(floor) {
		end = floor
	}
	ctx, cancel := context.WithDeadline(context.WithoutCancel(parent), end)
	defer cancel()
	i := r.integration
	if d.Granted {
		backend := w.handler.Backend
		slot := end.Sub(now) / 4
		if circuit, ok := backend.(CircuitBreakerBackend); ok && d.CircuitBreakerFailureThreshold > 0 && result.circuit != "" {
			observe, done := context.WithDeadline(ctx, now.Add(slot))
			err := circuit.RecordCircuitOutcome(observe, i.ID, d.LeaseID, d.CircuitBreakerFailureThreshold, d.CircuitBreakerOpenSeconds, result.circuit)
			done()
			if err != nil {
				w.cleanupErrors.WithLabelValues(r.binding.Provider, "circuit").Inc()
			}
		}
		delay := time.Until(result.retryAt)
		if cooldown, ok := backend.(ProviderCooldownBackend); ok && result.providerTransient() && delay > 0 {
			record, done := context.WithDeadline(ctx, now.Add(2*slot))
			err := cooldown.RecordProviderCooldown(record, i.ID, i.PolicyRevision, delay)
			done()
			if err != nil {
				w.cleanupErrors.WithLabelValues(r.binding.Provider, "cooldown").Inc()
			}
		}
		release, stop := context.WithDeadline(ctx, now.Add(3*slot))
		err := backend.Release(release, i.ID, d.LeaseID)
		stop()
		if err != nil {
			w.cleanupErrors.WithLabelValues(r.binding.Provider, "release").Inc()
		}
	}
	err := w.runs.RecordWebSearchAttempt(ctx, run.AccountID, WebSearchAttempt{
		RunID: run.RunID, IntegrationID: i.ID, Provider: r.binding.Provider, Fallback: fallback,
		DurationMS: now.Sub(r.started).Milliseconds(), ResultCount: result.count, Outcome: result.outcome,
	})
	if err != nil {
		w.cleanupErrors.WithLabelValues(r.binding.Provider, "audit").Inc()
	}
	return err
}
