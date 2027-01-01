// Package canary (issue #976 / ADR-122 / SAFE-RELEASES-A) — runtime
// walker that advances canary ladder steps on a tick boundary.
//
// The catalog (pkg/api/canary) lives separately so pkg/api stays free
// of pkg/state import cycles; pkg/canary is the runtime twin — it
// imports pkg/api for the DeploymentResponse wire shape but does
// NOT import pkg/state (it talks to the store via a Store interface
// declared in this file, satisfied by pkg/state.Store's
// ListCanaryInFlight). The reason pkg/canary
// avoids the concrete pkg/state: cmd/meterd wires both packages and
// the meterd runtime must compile cleanly even when the meterd
// binary is cross-compiled to a machine without /dev/kvm (the
// Metal-test seam at deploy/lima).
//
// Once(ctx) is the single method cmd/meterd calls per tick. It walks
// state.ListCanaryInFlight, computes the next step on a wall-clock
// boundary, calls APID's atomic AdvanceCanary endpoint (apid-authoritative
// per CLAUDE.md ownership), which stamps traffic, canary state, terminal
// rollout state, and the deployment_audit row together.
// Per-row failures log + skip so a single broken canary never halts
// the tick.
package canary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	canarycatalog "github.com/onebox-faas/faas/pkg/api/canary"
	"github.com/onebox-faas/faas/pkg/releasegate"
	"github.com/onebox-faas/faas/pkg/wire"
)

// Store is the slice of pkg/state.Store the runtime needs. Declared
// here (not imported) so pkg/canary stays import-cycle-free. The
// concrete *state.PgStore / *state.MemStore satisfy this surface via
// their own method sets.
type Store interface {
	ListCanaryInFlight(ctx context.Context) ([]CanaryRow, error)
}

type eventLossSampler interface {
	SampleCanaryEventLoss(context.Context, string) error
}

// MirrorSummary is the aggregate signal used by a mirror_clean stage
// condition. It deliberately mirrors only the fields needed by the
// progression decision so pkg/canary stays independent of pkg/state.
type MirrorSummary struct {
	TotalInvocations int
	StatusDiffCount  int
	SchemaDiffCount  int
	BodyDiffCount    int
	CrashCount       int
}

// MirrorSummaryStore is an optional extension implemented by the meterd
// adapter. Keeping it separate from Store preserves the small test seam for
// deployments that do not use traffic mirroring.
type MirrorSummaryStore interface {
	MirrorSummaryForDeployment(ctx context.Context, appID, deploymentID string, since time.Time) (MirrorSummary, error)
}

// SafeReleaseHealthStore exposes the durable health signals that are allowed
// to block a canary promotion. The meterd adapter implements this by reading
// enabled alert rules; keeping the interface here avoids importing pkg/state
// into the runtime package.
//
// Only rules with an explicit rollback/demote action are returned. A
// webhook-only alert is notification-only and must not unexpectedly freeze a
// customer's rollout.
type SafeReleaseHealthStore interface {
	FiringSafeReleaseSignals(ctx context.Context, appID string) ([]HealthSignal, error)
}

// CircuitBreakerStore reads the candidate and its stable predecessor over
// the same bounded rollout window, plus the candidate's OOM counter. The
// adapter lives in meterd so this package does not depend on pkg/state or a
// concrete Prometheus client.
// ReleaseGateChecker is an optional Store extension that judges the app's
// release gates (ADR-20261019071734) for the candidate against its stable
// predecessor since the rollout started.
type ReleaseGateChecker interface {
	ReleaseGateVerdict(ctx context.Context, row CanaryRow, stableDeploymentID string, now time.Time) (releasegate.Verdict, error)
}

type CircuitBreakerStore interface {
	CircuitBreakerObservation(ctx context.Context, row CanaryRow, since, now time.Time) (CircuitBreakerObservation, error)
}

// HealthSignal is the small, log-safe projection of a firing safe-release
// alert. It intentionally excludes thresholds and observed values because the
// progression worker only needs an explanation for why it held the ladder.
type HealthSignal struct {
	RuleID      string
	RuleName    string
	Metric      string
	Action      string
	LastFiredAt time.Time
}

// rolloutRecoveryClient is the optional APID recovery surface used when a
// mirror_clean condition observes a drift. The production api.Client
// implements it; tests that exercise ordinary wall-clock progression do not
// need to grow their fake.
type rolloutRecoveryClient interface {
	RecoverRollout(ctx context.Context, slug, action, reason string) (api.RolloutTransitionResponse, error)
}

type exactRolloutRecoveryClient interface {
	RecoverDeploymentRolloutAndIdempotencyKey(ctx context.Context, deploymentID, predecessorDeploymentID, action, reason, idempotencyKey string) (api.RolloutTransitionResponse, error)
}

// CanaryRow is the subset of state.Deployment the runtime reads.
// Mirrors the column names from migration 00480 so pkg/canary has
// zero dependency on pkg/state's package-level types. pkg/state.Store
// returns []state.Deployment; the meterd wiring wraps each row into
// this shape at the seam.
type CanaryRow struct {
	ID               string
	AppID            string
	AppSlug          string
	Scope            string
	CanaryPreset     string
	CanaryStep       int
	CanaryTotalSteps int
	// TrafficPercent is the candidate's current share; rollout decision
	// records report it (ADR-1447).
	TrafficPercent    int
	CanaryStepStarted time.Time
	RolloutStarted    time.Time
	RolloutState      string
	// CanaryStages is the jsonb-serialised custom ladder when
	// CanaryPreset == "custom" (SAFE-RELEASES production-leveling
	// Stream F, migrations/00487). nil/empty for catalog presets
	// (none/slow/balanced/aggressive/1-10-50-100) and for pre-PR
	// rows. The runtime reads this column only when
	// CanaryPreset == "custom"; the catalog resolution for the
	// other 5 names stays on canarycatalog.LookupPreset.
	CanaryStages json.RawMessage
}

// APIDClient is the slice of pkg/api.Client the runtime needs to
// shift traffic. Declared locally so pkg/canary can be tested with
// a fake client.
type APIDClient interface {
	AdvanceCanary(ctx context.Context, id string, expectedStep int) (api.CanaryAdvanceResponse, error)
}

// Progression drives the canary_progression tick. Construct via
// NewProgression in cmd/meterd; tests build one inline.
type Progression struct {
	Store Store
	APID  APIDClient
	Ops   *wire.OpsMetrics
	Log   *slog.Logger
	Now   func() time.Time
}

// NewProgression builds a Progression with nil-coerced Log / Now so
// a misconfigured daemon cannot silently skip audit emits (the
// runtime fails-soft via log.Warn; tests assert the audit emit).
func NewProgression(store Store, apid APIDClient, ops *wire.OpsMetrics, log *slog.Logger) *Progression {
	if log == nil {
		log = slog.Default()
	}
	if ops == nil {
		ops = wire.NewOpsMetrics("meter_test")
	}
	return &Progression{
		Store: store,
		APID:  apid,
		Ops:   ops,
		Log:   log,
		Now:   time.Now,
	}
}

// Once walks every in-flight canary row and advances the step on a
// wall-clock boundary. Returns the number of rows advanced for
// observability; per-row failures log + skip so a single broken row
// never halts the tick.
//
// Logic per row:
//  1. Resolve pkg/api/canary.LookupPreset(CanaryPreset). If the
//     catalog doesn't recognise the name (a typo'd column write),
//     log warn + skip — never crash the daemon.
//  2. If canary_step >= canary_total_steps → row already complete;
//     skip (defensive — the predicate in ListCanaryInFlight should
//     have excluded it).
//  3. Compute next step = canary_step + 1. If next >= total, this
//     is the terminal step → APID completes the rollout in the same write.
//  4. If the current stage declares mirror_clean, require the configured
//     clean mirror window before considering the wall-clock boundary. A
//     diff aborts through the rollout recovery endpoint.
//  5. Compare elapsed = Now() - canary_step_started_at against the
//     current stage's Duration. If < Duration → still on this step,
//     skip.
//  6. Call APID.AdvanceCanary(deployment_id, expected_step).
//     APID derives the next percentage and commits the CAS + traffic + audit
//     atomically. On error → log warn + skip.
//  7. Increment ops.CanaryProgressionAdvancedTotal().
func (p *Progression) Once(ctx context.Context) (Stats, error) {
	if p.Store == nil {
		return Stats{}, errors.New("canary: nil Store")
	}
	if p.APID == nil {
		return Stats{}, errors.New("canary: nil APID client")
	}
	rows, err := p.Store.ListCanaryInFlight(ctx)
	if err != nil {
		return Stats{}, fmt.Errorf("canary: list in-flight: %w", err)
	}
	stats := Stats{}
	if len(rows) == 0 {
		return stats, nil
	}
	now := p.now()
	sampler, _ := p.Store.(eventLossSampler)
	for _, row := range rows {
		if sampler != nil {
			if err := sampler.SampleCanaryEventLoss(ctx, row.ID); err != nil {
				p.Log.Warn("canary: sample event loss", "deployment_id", row.ID, "err", err)
			}
		}
		// SAFE-RELEASES production-leveling Stream F: when
		// CanaryPreset == "custom", the per-row stages live on
		// the deployment row's canary_stages jsonb column. The
		// catalog lookup returns a Preset with empty Stages
		// (catalog membership is what makes AllowedCanaryPreset
		// return true at write time); we rehydrate the actual
		// ladder from row.CanaryStages via canarycatalog.
		// LookupCustomPreset so the orchestrator's StageAt /
		// TotalSteps path is uniform with catalog presets.
		var preset canarycatalog.Preset
		var ok bool
		if row.CanaryPreset == "custom" {
			if len(row.CanaryStages) == 0 {
				p.Log.Warn("canary: custom preset with empty canary_stages; skipping",
					"deployment_id", row.ID)
				stats.SkippedUnknownPreset++
				continue
			}
			var customStages []canarycatalog.CustomStage
			if uerr := json.Unmarshal(row.CanaryStages, &customStages); uerr != nil || len(customStages) == 0 {
				p.Log.Warn("canary: custom preset stages unparseable; skipping",
					"deployment_id", row.ID, "err", uerr)
				stats.SkippedUnknownPreset++
				continue
			}
			custom, verr := canarycatalog.LookupCustomPreset(customStages)
			if verr != nil {
				p.Log.Warn("canary: custom preset validation failed; skipping",
					"deployment_id", row.ID, "err", verr)
				stats.SkippedUnknownPreset++
				continue
			}
			preset = custom
			ok = true
		} else {
			preset, ok = canarycatalog.LookupPreset(row.CanaryPreset)
			if !ok {
				p.Log.Warn("canary: unrecognised preset; skipping",
					"deployment_id", row.ID, "preset", row.CanaryPreset)
				stats.SkippedUnknownPreset++
				continue
			}
		}
		if row.CanaryStep < 0 || row.CanaryStep >= preset.TotalSteps() {
			p.Log.Warn("canary: step out of bounds; skipping",
				"deployment_id", row.ID, "step", row.CanaryStep, "total", preset.TotalSteps())
			stats.SkippedOutOfBounds++
			continue
		}
		currentStage, _ := preset.StageAt(row.CanaryStep)
		nextStep := row.CanaryStep + 1
		if nextStep >= preset.TotalSteps() {
			// Already on the terminal stage — should be unreachable
			// because the predicate excludes it, but defensive.
			stats.SkippedAlreadyTerminal++
			continue
		}
		nextStage, ok := preset.StageAt(nextStep)
		if !ok {
			stats.SkippedOutOfBounds++
			continue
		}
		if nextStage.Percent == 100 && p.recoverEventLossHold(ctx, row, now, &stats) {
			continue
		}
		// Wall-clock boundary: only advance when the current step's
		// Duration has elapsed since canary_step_started_at. Migration
		// 00517 (SAFE-RELEASES code-review hardening) locked the
		// column to NOT NULL DEFAULT NOW(), so the IsZero() branch
		// below is belt-and-braces for write paths that bypass the
		// schema default (e.g. a future code path that forgets to
		// stamp the timestamp; a rolled-back deployment row from a
		// pre-00517 backup). When we see zero, log + bump the
		// zero-timestamp counter so operators have visibility — and
		// still run the wall-clock check so behavior matches
		// pre-migration (elapsed = 56 years > Duration → advance).
		if row.CanaryStepStarted.IsZero() {
			p.Log.Warn("canary: canary_step_started_at is zero time; treating as 'advance now' (post-00517 schema default should prevent this)",
				"deployment_id", row.ID,
				"canary_preset", row.CanaryPreset,
				"canary_step", row.CanaryStep,
				"canary_total_steps", row.CanaryTotalSteps)
			if p.Ops != nil {
				if c := p.Ops.CanaryProgressionZeroTimestampTotal(); c != nil {
					c.Inc()
				}
			}
		}
		if !p.profileGateRecoveryReady(ctx, row, &stats) {
			continue
		}
		if !p.routeHealthRecoveryReady(ctx, row, &stats) {
			continue
		}
		if currentStage.MirrorClean != nil && !p.mirrorCleanReady(ctx, row, currentStage.MirrorClean, now, &stats) {
			continue
		}
		ready, record := p.circuitBreakerReady(ctx, row, currentStage, now, &stats)
		if !ready {
			continue
		}
		// Past the first stage, an idle app has no users for the remaining
		// stages to protect: go to 100% now (ADR-1321 amendment 1). The
		// breaker above already ran this tick's abort and gate checks.
		var idle *api.RolloutDecision
		if row.CanaryStep >= 1 {
			idle = p.idleAppRecord(ctx, row, now)
		}
		if idle != nil {
			record = idle
		}
		// Before the timer ends, only conclusive evidence on a stage paced
		// by evidence (ADR-1321) comes back with a record.
		elapsed := now.Sub(row.CanaryStepStarted)
		early := elapsed < currentStage.Duration
		if early && record == nil {
			stats.SkippedNotElapsed++
			continue
		}
		if !p.safeReleaseHealthReady(ctx, row, now, &stats) {
			continue
		}
		// Advance through APID's atomic state transition. The endpoint
		// derives nextStage.Percent from the persisted preset, so the
		// runtime cannot apply a stale or caller-invented traffic value.
		response, err := p.advance(ctx, row, record)
		if err != nil {
			switch problemCode(err) {
			case api.CodeRouteGateBlocked, api.CodeRouteHealthBlocked, api.CodeProfileGateBlocked:
				stats.SkippedRouteGate++
				continue
			case api.CodeCanaryCachePreparing, api.CodeCanaryCacheHeld:
				stats.SkippedCachePreparation++
				continue
			case api.CodeReleaseApprovalRequired, api.CodeReleaseApprovalRejected:
				// ADR-20261020085706: apid recorded why the release waits,
				// and aborts it at the approval timeout.
				stats.SkippedAwaitingApproval++
				continue
			case api.CodeVisualCheckRequired:
				// ADR-20261229210000: apid recorded why the release waits.
				stats.SkippedAwaitingApproval++
				continue
			case api.CodeEventLossBudgetExceeded, api.CodeEventLossScanEmpty, api.CodeEventLossScanTruncated,
				api.CodeEventLossMinimumSamples, api.CodeEventLossObservationStale:
				stats.SkippedEventLoss++
				continue
			}
			p.Log.Warn("canary: advance failed",
				"deployment_id", row.ID, "to_percent", nextStage.Percent, "err", err)
			stats.Errors++
			if p.Ops != nil {
				if c := p.Ops.CanaryProgressionErrorsTotal("advance"); c != nil {
					c.Inc()
				}
			}
			continue
		}
		if response.ProfileGate != nil && response.ProfileGate.Status == "rolled_back" {
			stats.Aborted++
			continue
		}
		if early {
			stats.EarlyAdvanced++
			p.Log.Info("canary: stage advanced before its timer on clean evidence",
				"deployment_id", row.ID,
				"rule", record.Rule,
				"elapsed", elapsed.Round(time.Second).String(),
				"stage_duration", currentStage.Duration.String())
		}
		stats.Advanced++
		if p.Ops != nil {
			if c := p.Ops.CanaryProgressionAdvancedTotal(row.CanaryPreset); c != nil {
				c.Inc()
			}
		}
		if idle != nil {
			stats.IdleAppAdvanced++
			p.advanceIdleRemainder(ctx, row, preset, *idle, &stats)
		}
		// APID owns the terminal rollout_state transition; the next
		// list predicate excludes complete rows.
	}
	return stats, nil
}

func (p *Progression) mirrorCleanReady(ctx context.Context, row CanaryRow, condition *canarycatalog.MirrorCleanCondition, now time.Time, stats *Stats) bool {
	checker, ok := p.Store.(MirrorSummaryStore)
	if !ok {
		p.Log.Warn("canary: mirror_clean condition unavailable; store has no mirror summary reader",
			"deployment_id", row.ID)
		stats.Errors++
		return false
	}
	summary, err := checker.MirrorSummaryForDeployment(ctx, row.AppID, row.ID, now.Add(-time.Duration(condition.WindowSeconds)*time.Second))
	if err != nil {
		p.Log.Warn("canary: mirror_clean summary failed",
			"deployment_id", row.ID, "err", err)
		stats.Errors++
		return false
	}
	if summary.StatusDiffCount > 0 || summary.SchemaDiffCount > 0 || summary.BodyDiffCount > 0 || summary.CrashCount > 0 {
		p.abortMirrorDrift(ctx, row, condition.WindowSeconds, summary, stats)
		return false
	}
	if summary.TotalInvocations < condition.MinInvocations {
		stats.SkippedMirrorNotReady++
		return false
	}
	return true
}

// safeReleaseHealthReady holds promotion while an explicitly actionable
// health alert is firing. This closes the race where the alert evaluator has
// detected a regression but the independent wall-clock progression tick would
// otherwise promote before the rollback/demotion request lands.
//
// The store is optional for the package's small unit-test seam. Production's
// canaryStoreAdapter always implements it; when present, a read error fails
// closed and leaves the canary at its current traffic share.
func (p *Progression) safeReleaseHealthReady(ctx context.Context, row CanaryRow, now time.Time, stats *Stats) bool {
	checker, ok := p.Store.(SafeReleaseHealthStore)
	if !ok {
		return true
	}
	signals, err := checker.FiringSafeReleaseSignals(ctx, row.AppID)
	if err != nil {
		p.Log.Warn("canary: safe-release health gate unavailable; holding promotion",
			"deployment_id", row.ID, "err", err)
		stats.Errors++
		p.recordHold(ctx, row, rolloutDecisionRecord(row, api.RolloutRuleHoldObservation,
			"safe-release health alerts could not be read", nil, time.Time{}, now))
		return false
	}
	if len(signals) == 0 {
		return true
	}
	stats.SkippedHealthGate++
	if p.Ops != nil {
		if c := p.Ops.CanaryProgressionHealthGateBlockedTotal(); c != nil {
			c.Inc()
		}
	}
	first := signals[0]
	p.recordHold(ctx, row, rolloutDecisionRecord(row, api.RolloutRuleHoldHealthAlert,
		fmt.Sprintf("%d safe-release health alert(s) with a rollback action firing (metric %s)", len(signals), first.Metric),
		nil, time.Time{}, now))
	p.Log.Warn("canary: promotion held by firing safe-release health alert",
		"deployment_id", row.ID,
		"rule_id", first.RuleID,
		"rule_name", first.RuleName,
		"metric", first.Metric,
		"action", first.Action,
		"last_fired_at", first.LastFiredAt,
		"firing_rules", len(signals))
	return false
}

// circuitBreakerReady reads the always-on deployment health policy before a
// canary can gain more traffic. Clear 5xx, p95, or OOM regressions abort via
// APID's atomic rollout-recovery transaction. Inconclusive samples hold only
// at the stage boundary, so the normal stage timer still controls exposure.
//
// The returned record is the evidence for an advance taken this tick
// (ADR-1447); holds are reported to APID here and aborts carry their record.
// Before the stage's timer ends the record is nil unless the stage is paced
// by evidence and that evidence is conclusive and clean (ADR-1321).
func (p *Progression) circuitBreakerReady(ctx context.Context, row CanaryRow, stage canarycatalog.Stage, now time.Time, stats *Stats) (bool, *api.RolloutDecision) {
	checker, ok := p.Store.(CircuitBreakerStore)
	if !ok {
		p.Log.Error("canary: circuit-breaker observation unavailable; holding promotion",
			"deployment_id", row.ID, "err", "store does not implement CircuitBreakerStore")
		stats.Errors++
		stats.SkippedCircuitBreaker++
		p.recordCircuitBreakerEvent("hold_observation_unavailable")
		p.recordHold(ctx, row, rolloutDecisionRecord(row, api.RolloutRuleHoldObservation,
			"circuit-breaker observation unavailable", nil, time.Time{}, now))
		return false, nil
	}
	since := row.CanaryStepStarted
	if since.IsZero() {
		since = now.Add(-5 * time.Minute)
	}
	observation, err := checker.CircuitBreakerObservation(ctx, row, since, now)
	if err != nil {
		p.Log.Warn("canary: circuit-breaker observation unavailable; holding promotion",
			"deployment_id", row.ID, "err", err)
		stats.Errors++
		stats.SkippedCircuitBreaker++
		p.recordCircuitBreakerEvent("hold_observation_unavailable")
		p.recordHold(ctx, row, rolloutDecisionRecord(row, api.RolloutRuleHoldObservation,
			"circuit-breaker observation unavailable", nil, since, now))
		return false, nil
	}
	decision := EvaluateCircuitBreaker(observation)
	var gateResults []api.ReleaseGateResult
	if decision.Action != CircuitBreakerAbort && observation.HasStable {
		verdict := p.releaseGateVerdict(ctx, row, observation.StableDeploymentID, now)
		if verdict.Failed != nil {
			gateDecision := CircuitBreakerDecision{Action: CircuitBreakerAbort, Reason: verdict.Summary()}
			record := rolloutDecisionRecord(row, api.RolloutRuleAbortReleaseGate, gateDecision.Reason, &observation, since, now)
			record.Gates = verdict.Results
			p.abortCircuitBreaker(ctx, row, gateDecision, observation, record, stats)
			return false, nil
		}
		gateResults = verdict.Results
	}
	elapsed := now.Sub(row.CanaryStepStarted)
	beforeTimer := elapsed < stage.Duration
	if stage.Audience != nil && observation.HasStable && decision.Action != CircuitBreakerAbort {
		if beforeTimer {
			return true, nil
		}
		return p.audienceStageReady(ctx, row, decision, observation, gateResults, since, now, stats)
	}
	switch decision.Action {
	case CircuitBreakerAdvance:
		rule := circuitBreakerRule(decision)
		if beforeTimer && (rule != api.RolloutRuleAdvanceHealthy || !earlyAdvanceAllowed(stage, elapsed)) {
			// Without a predecessor there is no evidence to pace by.
			return true, nil
		}
		record := rolloutDecisionRecord(row, rule, decision.Reason, &observation, since, now)
		record.Gates = gateResults
		return true, &record
	case CircuitBreakerAbort:
		record := rolloutDecisionRecord(row, circuitBreakerRule(decision), decision.Reason, &observation, since, now)
		if p.abortCircuitBreaker(ctx, row, decision, observation, record, stats) {
			return false, nil
		}
		// If APID is temporarily unavailable, keep the candidate at the
		// current weight and retry the same safe decision on the next tick.
		return false, nil
	default:
		held := elapsed - stage.Duration
		if held < 0 && (!earlyAdvanceAllowed(stage, elapsed) || !ProbeEvidenceAdvanceAllowed(decision, observation)) {
			return true, nil
		}
		if ProbeEvidenceAdvanceAllowed(decision, observation) {
			p.Log.Info("canary: advancing low-traffic stage on synthetic probe evidence",
				"deployment_id", row.ID,
				"stable_deployment_id", observation.StableDeploymentID,
				"candidate_probes", observation.Candidate.ProbeRequests,
				"candidate_probe_5xx", observation.Candidate.ProbeServerErrors,
				"stable_probes", observation.Stable.ProbeRequests,
				"stable_probe_5xx", observation.Stable.ProbeServerErrors)
			stats.ProbeEvidenceAdvanced++
			p.recordCircuitBreakerEvent("advance_probe_evidence")
			record := rolloutDecisionRecord(row, api.RolloutRuleAdvanceProbeEvidence, decision.Reason, &observation, since, now)
			return true, &record
		}
		// A stage nobody called advances at its boundary: holding it longer
		// cannot produce evidence (ADR-1446 amendment 3).
		noTraffic := held >= 0 && NoTrafficStage(observation)
		if (held >= api.CanaryLowTrafficMaxHold || noTraffic) && LowTrafficAdvanceAllowed(decision, observation) {
			p.Log.Info("canary: advancing low-traffic stage on clean evidence",
				"deployment_id", row.ID,
				"stable_deployment_id", observation.StableDeploymentID,
				"reason", decision.Reason,
				"no_traffic", noTraffic,
				"held", held.Round(time.Second).String())
			stats.LowTrafficAdvanced++
			p.recordCircuitBreakerEvent("advance_low_traffic")
			record := rolloutDecisionRecord(row, api.RolloutRuleAdvanceLowTraffic, decision.Reason, &observation, since, now)
			return true, &record
		}
		p.Log.Warn("canary: circuit breaker is inconclusive; holding promotion",
			"deployment_id", row.ID,
			"stable_deployment_id", observation.StableDeploymentID,
			"reason", decision.Reason)
		stats.SkippedCircuitBreaker++
		p.recordCircuitBreakerEvent(circuitBreakerHoldEvent(decision.Reason))
		p.recordHold(ctx, row, rolloutDecisionRecord(row, circuitBreakerHoldEvent(decision.Reason), decision.Reason, &observation, since, now))
		return false, nil
	}
}

// idleAppRecord returns the evidence for taking an idle app's rollout to
// 100% (ADR-1321 amendment 1), or nil. It reads the candidate and its
// predecessor from api.CanaryIdleAppLookback before the rollout started:
// fewer than api.CanaryIdleAppMaxRequests real requests on both together,
// clean synthetic probes and clean OOM and liveness signals. Agents redeploy
// quiet apps many times; each later stage otherwise held about 90 s for
// probes while no user could be affected (31 of 66 adaptive rollouts on
// production, 2026-11-20..12-04).
func (p *Progression) idleAppRecord(ctx context.Context, row CanaryRow, now time.Time) *api.RolloutDecision {
	if row.RolloutStarted.IsZero() {
		return nil
	}
	checker, ok := p.Store.(CircuitBreakerStore)
	if !ok {
		return nil
	}
	since := row.RolloutStarted.Add(-api.CanaryIdleAppLookback)
	observation, err := checker.CircuitBreakerObservation(ctx, row, since, now)
	if err != nil || !observation.HasStable {
		// The normal ladder carries on; its own read reports the error.
		return nil
	}
	if !ProbeEvidenceAdvanceAllowed(EvaluateCircuitBreaker(observation), observation) {
		return nil
	}
	summary := fmt.Sprintf("idle app: %d real requests since %s; synthetic probes clean, skipping the remaining stages",
		observation.Candidate.Requests+observation.Stable.Requests, since.UTC().Format(time.RFC3339))
	record := rolloutDecisionRecord(row, api.RolloutRuleAdvanceProbeEvidence, summary, &observation, since, now)
	if !api.IdleAppRolloutDecision(&record, row.CanaryStep, row.RolloutStarted) {
		return nil
	}
	return &record
}

// advanceIdleRemainder takes the stages after the one just advanced to 100%
// on the same idle-app evidence. APID checks the record again at each step;
// a refusal leaves the rollout on its normal ladder from that stage.
func (p *Progression) advanceIdleRemainder(ctx context.Context, row CanaryRow, preset canarycatalog.Preset, record api.RolloutDecision, stats *Stats) {
	for step := row.CanaryStep + 1; step < preset.TotalSteps()-1; step++ {
		stage, ok := preset.StageAt(step)
		if !ok {
			return
		}
		next := row
		next.CanaryStep, next.TrafficPercent = step, stage.Percent
		r := record
		r.Step, r.TrafficPercent = step, stage.Percent
		if _, err := p.advance(ctx, next, &r); err != nil {
			p.Log.Info("canary: idle-app advance refused; continuing on the normal ladder",
				"deployment_id", row.ID, "step", step, "err", err)
			return
		}
		stats.Advanced++
		stats.IdleAppAdvanced++
		if p.Ops != nil {
			if c := p.Ops.CanaryProgressionAdvancedTotal(row.CanaryPreset); c != nil {
				c.Inc()
			}
		}
	}
}

// earlyAdvanceAllowed reports whether a stage paced by evidence (ADR-1321)
// has run long enough to advance before its timer on conclusive evidence.
// Rollout-wide OOM and liveness signals cover the earlier stages too.
func earlyAdvanceAllowed(stage canarycatalog.Stage, elapsed time.Duration) bool {
	return stage.MinDuration > 0 && elapsed >= stage.MinDuration
}

// advance asks APID for one step, carrying the evidence when the client can
// record it (ADR-1447).
// problemCode is the API problem code behind err. apid's client wraps a
// problem in *api.APIError; narrow test clients return *api.Problem.
func problemCode(err error) string {
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Problem.Code
	}
	var problem *api.Problem
	if errors.As(err, &problem) {
		return problem.Code
	}
	return ""
}

func (p *Progression) advance(ctx context.Context, row CanaryRow, record *api.RolloutDecision) (api.CanaryAdvanceResponse, error) {
	if client, ok := p.APID.(decisionAdvanceClient); ok && record != nil {
		err := record.Validate()
		if err == nil {
			return client.AdvanceCanaryWithDecision(ctx, row.ID, row.CanaryStep, *record)
		}
		p.Log.Warn("canary: rollout decision record invalid; advancing without it",
			"deployment_id", row.ID, "rule", record.Rule, "err", err)
	}
	return p.APID.AdvanceCanary(ctx, row.ID, row.CanaryStep)
}

func (p *Progression) abortCircuitBreaker(ctx context.Context, row CanaryRow, decision CircuitBreakerDecision, observation CircuitBreakerObservation, record api.RolloutDecision, stats *Stats) bool {
	recovery, ok := p.APID.(exactRolloutRecoveryClient)
	if !ok || observation.StableDeploymentID == "" {
		p.Log.Error("canary: circuit-breaker abort unavailable; holding candidate traffic",
			"deployment_id", row.ID, "stable_deployment_id", observation.StableDeploymentID)
		stats.Errors++
		stats.SkippedCircuitBreaker++
		p.recordCircuitBreakerEvent("hold_recovery_failed")
		return false
	}
	// Keep the idempotent request body stable across retries. Detailed observed
	// values are logged; the durable reason records which guard tripped.
	reason := "circuit breaker: candidate release failed a health check; restoring predecessor " + observation.StableDeploymentID
	switch {
	case strings.HasPrefix(decision.Reason, "workload OOM"):
		reason = "circuit breaker: workload OOM kill detected; restoring predecessor " + observation.StableDeploymentID
	case strings.HasPrefix(decision.Reason, "5xx regression"):
		reason = "circuit breaker: 5xx error rate regression; restoring predecessor " + observation.StableDeploymentID
	case strings.HasPrefix(decision.Reason, "p95 latency regression"):
		reason = "circuit breaker: p95 latency regression; restoring predecessor " + observation.StableDeploymentID
	case strings.HasPrefix(decision.Reason, "cold-boot request latency regression"):
		reason = "circuit breaker: cold-boot request latency regression; restoring predecessor " + observation.StableDeploymentID
	case strings.HasPrefix(decision.Reason, "CPU/request regression"):
		reason = "circuit breaker: CPU per request regression; restoring predecessor " + observation.StableDeploymentID
	case strings.HasPrefix(decision.Reason, "dependency error regression"):
		reason = "circuit breaker: managed dependency error regression; restoring predecessor " + observation.StableDeploymentID
	case strings.HasPrefix(decision.Reason, "crash loop"):
		reason = "circuit breaker: crash loop (repeated liveness restarts); restoring predecessor " + observation.StableDeploymentID
	case strings.HasPrefix(decision.Reason, "release gate"):
		// Name the gate: "a release gate failed" left the customer to guess
		// which one (Hunt 12 H12-36). The name is stable across retries; the
		// observed values after it are not, so they stay in the log.
		if name := releaseGateName(decision.Reason); name != "" {
			reason = "circuit breaker: release gate " + name + " failed; restoring predecessor " + observation.StableDeploymentID
		} else {
			reason = "circuit breaker: a release gate failed; restoring predecessor " + observation.StableDeploymentID
		}
	}
	key := "canary-circuit-breaker-abort-" + row.ID + "-" + observation.StableDeploymentID
	var err error
	if client, ok := p.APID.(decisionRecoveryClient); ok && record.Validate() == nil {
		_, err = client.RecoverDeploymentRolloutWithDecision(ctx, row.ID, observation.StableDeploymentID, "abort", reason, key, record)
	} else {
		_, err = recovery.RecoverDeploymentRolloutAndIdempotencyKey(ctx, row.ID, observation.StableDeploymentID, "abort", reason, key)
	}
	if err != nil {
		p.Log.Warn("canary: circuit-breaker abort failed",
			"deployment_id", row.ID, "stable_deployment_id", observation.StableDeploymentID, "reason", decision.Reason, "err", err)
		stats.Errors++
		stats.SkippedCircuitBreaker++
		p.recordCircuitBreakerEvent("hold_recovery_failed")
		return false
	}
	p.Log.Error("canary: circuit breaker aborted rollout",
		"deployment_id", row.ID,
		"stable_deployment_id", observation.StableDeploymentID,
		"reason", decision.Reason,
		"candidate_requests", observation.Candidate.Requests,
		"stable_requests", observation.Stable.Requests,
		"candidate_5xx", observation.Candidate.ServerErrors,
		"stable_5xx", observation.Stable.ServerErrors,
		"candidate_p95_ms", observation.Candidate.P95LatencyMS,
		"stable_p95_ms", observation.Stable.P95LatencyMS,
		"candidate_cold_boot_requests", observation.Candidate.ColdBootRequests,
		"stable_cold_boot_requests", observation.Stable.ColdBootRequests,
		"candidate_cold_boot_p95_ms", observation.Candidate.ColdBootP95LatencyMS,
		"stable_cold_boot_p95_ms", observation.Stable.ColdBootP95LatencyMS,
		"candidate_cpu_requests", observation.Candidate.CPURequests,
		"stable_cpu_requests", observation.Stable.CPURequests,
		"candidate_cpu_usec", observation.Candidate.CPUUsec,
		"stable_cpu_usec", observation.Stable.CPUUsec,
		"candidate_dependency_calls", observation.Candidate.DependencyCalls,
		"stable_dependency_calls", observation.Stable.DependencyCalls,
		"candidate_dependency_errors", observation.Candidate.DependencyErrors,
		"stable_dependency_errors", observation.Stable.DependencyErrors,
		"oom_kills", observation.OOMKills,
		"candidate_liveness_restarts", observation.CandidateLivenessRestarts,
		"stable_liveness_restarts", observation.StableLivenessRestarts)
	stats.Aborted++
	stats.CircuitBreakerAborted++
	p.recordCircuitBreakerEvent(circuitBreakerAbortEvent(decision.Reason))
	return true
}

func circuitBreakerAbortEvent(reason string) string {
	switch {
	case strings.HasPrefix(reason, "5xx regression"):
		return "abort_5xx"
	case strings.HasPrefix(reason, "p95 latency regression"):
		return "abort_p95_latency"
	case strings.HasPrefix(reason, "cold-boot request latency regression"):
		return "abort_cold_boot_p95"
	case strings.HasPrefix(reason, "CPU/request regression"):
		return "abort_cpu_per_request"
	case strings.HasPrefix(reason, "dependency error regression"):
		return "abort_dependency_errors"
	case strings.HasPrefix(reason, "workload OOM"):
		return "abort_oom"
	case strings.HasPrefix(reason, "crash loop"):
		return "abort_crash_loop"
	case strings.HasPrefix(reason, "release gate"):
		return "abort_release_gate"
	default:
		return "hold_recovery_failed"
	}
}

// releaseGateName is the gate a "release gate <name>: <summary>" decision
// names, or "" when the reason has another shape.
func releaseGateName(reason string) string {
	rest, ok := strings.CutPrefix(reason, "release gate ")
	if !ok {
		return ""
	}
	name, _, ok := strings.Cut(rest, ":")
	name = strings.TrimSpace(name)
	if !ok || name == "" || len(name) > 64 || strings.ContainsAny(name, " \t\r\n;") {
		return ""
	}
	return name
}

func circuitBreakerHoldEvent(reason string) string {
	switch {
	case strings.HasPrefix(reason, "insufficient request samples"):
		return "hold_insufficient_samples"
	case strings.HasPrefix(reason, "workload OOM signal unavailable"):
		return "hold_signal_unavailable"
	case strings.HasPrefix(reason, "liveness restart signal unavailable"):
		return "hold_signal_unavailable"
	case strings.HasPrefix(reason, "CPU/request signal unavailable"):
		return "hold_signal_unavailable"
	case strings.HasPrefix(reason, "dependency error signal unavailable"):
		return "hold_signal_unavailable"
	case strings.HasPrefix(reason, "insufficient CPU/request samples"):
		return "hold_insufficient_samples"
	default:
		return "hold_observation_unavailable"
	}
}

// releaseGateVerdict judges the app's release gates. A store without gates,
// or one that cannot read them, yields an empty verdict: gates detect
// failures and never hold a rollout on missing evidence.
func (p *Progression) releaseGateVerdict(ctx context.Context, row CanaryRow, stableDeploymentID string, now time.Time) releasegate.Verdict {
	checker, ok := p.Store.(ReleaseGateChecker)
	if !ok {
		return releasegate.Verdict{}
	}
	verdict, err := checker.ReleaseGateVerdict(ctx, row, stableDeploymentID, now)
	if err != nil {
		p.Log.Warn("canary: some release gates could not be read; judging the rest",
			"deployment_id", row.ID, "err", err)
	}
	return verdict
}

func (p *Progression) recordCircuitBreakerEvent(event string) {
	if p.Ops == nil {
		return
	}
	if counter := p.Ops.CanaryProgressionCircuitBreakerTotal(event); counter != nil {
		counter.Inc()
	}
}

func (p *Progression) abortMirrorDrift(ctx context.Context, row CanaryRow, windowSeconds int, summary MirrorSummary, stats *Stats) {
	recovery, ok := p.APID.(rolloutRecoveryClient)
	if !ok || row.AppSlug == "" {
		p.Log.Warn("canary: mirror_clean drift cannot abort rollout; recovery client or app slug unavailable",
			"deployment_id", row.ID, "app_slug", row.AppSlug)
		stats.Errors++
		return
	}
	reason := fmt.Sprintf("mirror_clean failed: total_invocations=%d status_diff_count=%d schema_diff_count=%d body_diff_count=%d crash_count=%d window_s=%d",
		summary.TotalInvocations, summary.StatusDiffCount, summary.SchemaDiffCount, summary.BodyDiffCount, summary.CrashCount, windowSeconds)
	if _, err := recovery.RecoverRollout(ctx, row.AppSlug, "abort", reason); err != nil {
		p.Log.Warn("canary: mirror_clean rollout abort failed",
			"deployment_id", row.ID, "app_slug", row.AppSlug, "err", err)
		stats.Errors++
		return
	}
	stats.Aborted++
}

func (p *Progression) now() time.Time {
	if p.Now == nil {
		return time.Now()
	}
	return p.Now()
}

// Stats is the per-tick observation surface for ops + tests.
// Per-row counters are exclusive — a row is counted in exactly one
// bucket per tick (Errors is its own bucket; SkippedNotElapsed is
// distinct from SkippedUnknownPreset).
type Stats struct {
	Advanced              int
	Errors                int
	Aborted               int
	CircuitBreakerAborted int
	SkippedCircuitBreaker int
	LowTrafficAdvanced    int
	ProbeEvidenceAdvanced int
	// EarlyAdvanced counts advances taken before the stage's timer
	// (ADR-1321); each is also counted in Advanced.
	EarlyAdvanced int
	// IdleAppAdvanced counts stage advances taken because the app was idle
	// (ADR-1321 amendment 1); each is also counted in Advanced.
	IdleAppAdvanced         int
	SkippedUnknownPreset    int
	SkippedOutOfBounds      int
	SkippedAlreadyTerminal  int
	SkippedNotElapsed       int
	SkippedMirrorNotReady   int
	SkippedHealthGate       int
	SkippedRouteGate        int
	SkippedCachePreparation int
	// SkippedAwaitingApproval counts releases waiting for people
	// (ADR-20261020085706).
	SkippedAwaitingApproval int
	SkippedEventLoss        int
	// SkippedGone counts rows whose app or deployment was deleted between
	// the list and a gate read.
	SkippedGone int
}
