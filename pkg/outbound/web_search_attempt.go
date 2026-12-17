package outbound

import (
	"context"
	"errors"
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
	outcome  string
	text     string
	count    int
	circuit  CircuitBreakerOutcome
	cooldown time.Duration
}

func (w *WebSearch) attempt(parent context.Context, run AgentRunIdentity, p *agentsearch.Policy, q agentsearch.Query, r searchRequest) searchResult {
	ctx, cancel := searchWorkContext(parent, r.started)
	defer cancel()
	i := r.integration
	d, err := w.handler.Backend.Admit(ctx, AdmissionSpec{IntegrationID: i.ID, AgentRun: true, RequireDailyLimit: true,
		RatePerSecond: i.RatePerSecond, Burst: i.Burst, MaxInFlight: i.MaxInFlight, DailyRequestLimit: i.DailyRequestLimit,
		LeaseTTL: i.RequestTimeout, PolicyRevision: i.PolicyRevision,
		CircuitBreakerFailureThreshold: i.CircuitBreakerFailureThreshold, CircuitBreakerOpenSeconds: i.CircuitBreakerOpenSeconds})
	var result searchResult
	switch {
	case err != nil:
		result.outcome = "unavailable"
	case d.Reason == ReasonMissingDailyLimit:
		result.outcome = "configuration"
	case !d.Granted:
		result.outcome = "limit"
	default:
		result = w.send(ctx, r, d, p, q.Limit)
	}
	if err := w.finishAttempt(parent, run, r, d, result, r.binding != p.Binding); err != nil {
		// A failed audit write must be visible and must not trigger fallback.
		result = searchResult{outcome: "audit_error"}
	}
	w.seconds.WithLabelValues(r.binding.Provider, result.outcome).Observe(time.Since(r.started).Seconds())
	return result
}

func (w *WebSearch) send(ctx context.Context, r searchRequest, d Decision, p *agentsearch.Policy, limit int) searchResult {
	h, i := w.handler, r.integration
	timeout := d.RequestTimeout
	if timeout <= 0 {
		timeout = i.RequestTimeout
	}
	if timeout > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, timeout)
		defer stop()
	}
	unavailable := searchResult{outcome: "unavailable"}
	if cooldown, ok := h.Backend.(ProviderCooldownBackend); ok {
		gate := d.ProviderGate
		if gate == nil {
			g, err := cooldown.AllowProviderRequest(ctx, i.ID, i.PolicyRevision)
			if err != nil {
				return unavailable
			}
			gate = &g
		}
		if !gate.Allowed {
			return unavailable
		}
	}
	if d.CircuitBreakerFailureThreshold > 0 {
		circuit, ok := h.Backend.(CircuitBreakerBackend)
		if !ok {
			return unavailable
		}
		if !d.CircuitClosed {
			gate, err := circuit.AllowCircuit(ctx, i.ID, d.LeaseID, d.CircuitBreakerFailureThreshold, d.CircuitBreakerOpenSeconds)
			if err != nil || !gate.Allowed {
				return unavailable
			}
		}
	}
	resp, err := h.Client.Do(r.req.WithContext(ctx))
	result := searchResult{outcome: "unavailable", circuit: outboundCircuitOutcome(resp, err)}
	if err != nil {
		return result
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		if delay, valid := retryAfterDelay(resp.Header.Get("Retry-After"), time.Now()); valid {
			result.cooldown = delay
		}
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode >= 500 && resp.StatusCode < 600):
		result.outcome = "transient"
	case resp.StatusCode != http.StatusOK:
		result.outcome = "rejected"
	default:
		// A 200 with a broken or unusable body isn't a successful probe.
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, api.AgentSearchMaxResponseBytes+1))
		if readErr == nil && ctx.Err() == nil {
			text, count, parseErr := p.Normalize(r.binding.Provider, limit, data, r.auth)
			if parseErr == nil && ctx.Err() == nil {
				result.outcome, result.text, result.count = "ok", text, count
				return result
			}
		}
		result.outcome, result.circuit = "invalid", CircuitOutcomeFailure
		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(readErr, context.Canceled) {
			result.circuit = CircuitOutcomeNeutral
		}
	}
	return result
}

// Circuit state, lease release and audit share a short cleanup budget. Bound
// the first two stages separately so a stuck write cannot starve the others.
func (w *WebSearch) finishAttempt(parent context.Context, run AgentRunIdentity, r searchRequest, d Decision, result searchResult, fallback bool) error {
	now := time.Now()
	end := r.started.Add(api.AgentSearchTimeoutSec * time.Second)
	if sooner := now.Add(searchCleanup); sooner.Before(end) {
		end = sooner
	}
	ctx, cancel := context.WithDeadline(context.WithoutCancel(parent), end)
	defer cancel()
	i := r.integration
	if d.Granted {
		backend := w.handler.Backend
		observe, done := context.WithDeadline(ctx, now.Add(searchCleanup/3))
		if circuit, ok := backend.(CircuitBreakerBackend); ok && d.CircuitBreakerFailureThreshold > 0 && result.circuit != "" {
			_ = circuit.RecordCircuitOutcome(observe, i.ID, d.LeaseID, d.CircuitBreakerFailureThreshold, d.CircuitBreakerOpenSeconds, result.circuit)
		}
		if cooldown, ok := backend.(ProviderCooldownBackend); ok && result.cooldown > 0 {
			_ = cooldown.RecordProviderCooldown(observe, i.ID, i.PolicyRevision, result.cooldown)
		}
		done()
		release, stop := context.WithDeadline(ctx, now.Add(2*searchCleanup/3))
		_ = backend.Release(release, i.ID, d.LeaseID)
		stop()
	}
	return w.runs.RecordWebSearchAttempt(ctx, run.AccountID, WebSearchAttempt{
		RunID: run.RunID, IntegrationID: i.ID, Provider: r.binding.Provider, Fallback: fallback,
		DurationMS: now.Sub(r.started).Milliseconds(), ResultCount: result.count, Outcome: result.outcome,
	})
}
