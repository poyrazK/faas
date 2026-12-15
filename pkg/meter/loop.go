package meter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/alerts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/canary"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/safedeploy"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// Loop runs the six meterd timers (sample / quota / stripe / dunning
// / residency / alerts) until the context cancels. Each timer fires
// on its own cadence; the first error from any goroutine is surfaced
// to the caller.
//
// The Loop never blocks the daemon's shutdown — every ticker selects on
// both its tick and ctx.Done. Production wires this from cmd/meterd;
// tests inject a fake clock + collaborators and step through ticks
// directly (NewLoop is just a constructor, no goroutines started until
// Run).
//
// Observability (PR feat/m7-meterd-observability): every tick body is
// wrapped in ops.Observe(name, dur, err) per ADR-015 and the spec §12
// Prometheus convention. The lastTick map is the source of truth for
// /healthz — see pkg/meter/health.go. ops and log may be nil; NewLoop
// coerces nil to a fresh test registry / slog.Default so callers don't
// have to special-case the zero value (mirrors scheddgrpc/server.go:54-56).
type Loop struct {
	store  state.Store
	cpu    CPUSource
	parker ScheddParker
	pusher billing.Provider
	// billingDisabled keeps sampling, quota enforcement, and the billing
	// health heartbeat active while provider delivery is intentionally paused.
	billingDisabled       bool
	financialBudgets      bool
	quietPauseRelease     func(platformflags.Subject) bool
	notif                 Notifier
	quotaWarningRequested func() bool
	quotaWarningCommands  QuotaWarningCommands
	// mailer is the customer-facing email sender (spec §171 "dunning +
	// quota mails reference email"). Shared with the dunning timer —
	// both loops hand off the same Sender via DunningSender's local
	// interface shape. nil falls back to a no-op sender in NewLoop so
	// tests don't have to thread a stub.
	mailer    DunningSender
	dunning   *Dunning
	residency *Residency
	// evaluator is the meterd-side alert evaluator (issue #396 /
	// ADR-045 PR 4). nil means the alerts tick is skipped — useful
	// for tests that don't exercise the alert surface, and matches
	// the residency zero-check below. The wire-up in cmd/meterd
	// instantiates the evaluator only when FAAS_PROMETHEUS_URL or
	// FAAS_HOST_AGE_IDENTITY_PATH are configured; on a stripped-down
	// dev box the evaluator stays nil and the loop runs five ticks.
	// Held as a concrete *alerts.Evaluator pointer so the loop can
	// call RunOnce directly (the AlertsEvaluator interface below is
	// what pkg/alerts implements; meterd holds the concrete pointer
	// so test doubles don't have to wrap the interface).
	evaluator *alerts.Evaluator
	now       func() time.Time
	log       *slog.Logger
	cfg       *Config
	ops       *wire.OpsMetrics
	// egress is the per-instance egress-byte reader (ADR-046,
	// step 8). nil falls back to the legacy 3-arg Sampler so
	// tests and consumers that have not been migrated to the
	// egress-aware form continue to pass without egress writes.
	// Set via Loop.WithEgress (the NewLoop-set path comes in
	// PR-2 once the gateway gRPC stream is wired).
	egress EgressSource

	// probe (ADR-098 PR-C) is the connection-aware upstream
	// probe driver. The production probe remains wired while its
	// runtime gate is off so a durable enable can take effect on the
	// next tick. nil still skips the tick for tests.
	probe *Probe
	// partitionCreate (ADR-098 PR-C) is the data_upstream_probes
	// partition-create cron. nil ⇒ the partition tick is
	// skipped. Set via WithPartitionCreate from cmd/meterd/main.go.
	partitionCreate func(ctx context.Context)
	// canaryProgression (issue #976 / ADR-122 / SAFE-RELEASES-A)
	// is the runtime walker that advances canary ladder steps
	// on a wall-clock boundary. nil ⇒ the tick is skipped
	// (FAAS_CANARY_PROGRESSION_TOKEN is off). Set via
	// WithCanaryProgression from cmd/meterd/main.go.
	canaryProgression *canary.Progression
	// safedeploy (issue #976 / ADR-122 / SAFE-RELEASES-F) is
	// the orchestrator tick that walks deployment rows in
	// {pending, rolling_out} and advances the rollout_state
	// machine. nil ⇒ the tick is skipped
	// (FAAS_SAFEDEPLOY_TOKEN is off or pkg/safedeploy isn't
	// wired). Set via WithSafeDeploy from cmd/meterd/main.go.
	safedeploy *safedeploy.Orchestrator

	lastTickMu sync.RWMutex
	// lastTick records the wall-clock time each named tick body last
	// completed (successfully or with a retained error). Keys mirror the runTicks "name" argument:
	// "sample", "stripe", "dunning", "residency", "alerts" are populated by
	// runTicks; "quota" is populated by runQuotaOnce (same field,
	// written outside runTicks because quota is loop-shaped, not
	// single-tick).
	lastTick map[string]time.Time
	// lastTickErr records the latest error for each timer. A failed billing
	// pass must not leave /healthz green merely because the ticker fired.
	lastTickErr map[string]string

	// pricedTerms maps an account to the month and terms whose price
	// snapshots recordFinancialPricing last confirmed stored. Only the sample
	// goroutine touches it.
	pricedTerms map[string]string

	// freePeriods caches when a Free account's Free period began this month
	// (freePeriodStart). Only the quota goroutine touches it.
	freePeriods map[string]freePeriod
}

// NewLoop wires the loop. The interfaces are local to pkg/meter so the
// daemon (cmd/meterd) can substitute test doubles without importing the
// concrete packages (scheddgrpc, stripex). dunning may be nil; tests
// that don't exercise dunning pass nil and the fourth goroutine is
// skipped. mailer may be nil; NewLoop coerces nil to noopDunningSender
// so callers don't have to special-case the zero value (mirrors
// ops/log coercion above). residency is wired unconditionally today
// (the gauge emit is the source of truth for the §12 dashboard panel
// and must not be skipped in production); the ops.SetResidentGBPerCustomer
// method is nil-safe so the loop tolerates a nil ops receiver. ops
// and log likewise may be nil — see the Loop doc comment.
//
// evaluator may be nil; tests that don't exercise alerts pass nil and
// the sixth goroutine is skipped. The single meterd process today
// has exactly one evaluator; the loop's contract is "at most one",
// matching the design note at pkg/alerts/evaluator.go (a future
// multi-replica meterd would parallelise via the
// alert_deliveries.idempotency_key UNIQUE constraint).
func NewLoop(store state.Store, cpu CPUSource, parker ScheddParker, pusher billing.Provider, notif Notifier, mailer DunningSender, dunning *Dunning, residency *Residency, evaluator *alerts.Evaluator, now func() time.Time, log *slog.Logger, cfg *Config, ops *wire.OpsMetrics) *Loop {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	if ops == nil {
		ops = wire.NewOpsMetrics("meter_test")
	}
	if mailer == nil {
		mailer = noopDunningSender{}
	}
	if residency == nil {
		residency = NewResidency(store, now, log, ops)
	}
	return &Loop{
		store: store, cpu: cpu, parker: parker, pusher: pusher, notif: notif,
		mailer: mailer, dunning: dunning, residency: residency, evaluator: evaluator,
		now: now, log: log, cfg: cfg, ops: ops,
		lastTick:    make(map[string]time.Time),
		lastTickErr: make(map[string]string),
	}
}

// WithEgress attaches an EgressSource to the loop. cmd/meterd calls
// this once at boot with the scheddEgressAdapter +
// gatewayEgressAdapter aggregator; tests that don't exercise
// egress leave it unwired (the loop falls back to the
// egress=nil branch and writes 0/0 to both columns). Returns
// the receiver so the call site is one line:
//
//	loop := meter.NewLoop(...).WithEgress(egress)
//
// ADR-046 (step 8). PR-2 extends the aggregator's body to read
// the gateway ring buffer; this setter is stable across both
// PRs.
func (l *Loop) WithEgress(egress EgressSource) *Loop {
	l.egress = egress
	return l
}

// WithBillingEnabled applies the deployment billing switch. Disabled ticks
// still record a successful heartbeat so /healthz remains truthful and green.
func (l *Loop) WithBillingEnabled(enabled bool) *Loop {
	l.billingDisabled = !enabled
	return l
}

// WithFinancialBudgets enables the independently observed monitoring and
// notification workers. It never enables workload stopping.
func (l *Loop) WithFinancialBudgets() *Loop {
	l.financialBudgets = true
	return l
}

func (l *Loop) pushBillingOnce(ctx context.Context, pusher *Pusher) error {
	if l.billingDisabled {
		return nil
	}
	_, err := pusher.PushPending(ctx, l.cfg.BillingLookback)
	return err
}

// WithProbe attaches the ADR-098 PR-C connection-aware probe
// driver. cmd/meterd wires it unconditionally so the durable
// data-placement flag can enable it without a restart; the probe
// itself is a no-op while disabled. Tests that don't exercise the
// probe surface may leave it unwired (the loop skips the tick when
// l.probe is nil — see Run and Health). Returns the receiver so
// the call site is one line:
//
//	loop := meter.NewLoop(...).WithProbe(meter.NewProbe(...))
//
// Nil receiver is rejected so a misconfigured daemon cannot
// silently disable the probe; a unit test that wants the nil
// path simply omits the setter call.
func (l *Loop) WithProbe(p *Probe) *Loop {
	if p == nil {
		return l
	}
	l.probe = p
	return l
}

// WithPartitionCreate attaches the data_upstream_probes
// partition-create cron. cmd/meterd wires a runtime-gated
// function; the durable data-placement flag controls whether a
// tick performs work. nil disables the tick entirely (Loop.Run
// skips the goroutine and Loop.Health omits "upstream_part" from
// /healthz). Returns the receiver so the call site mirrors
// WithProbe.
func (l *Loop) WithPartitionCreate(fn func(ctx context.Context)) *Loop {
	if fn == nil {
		return l
	}
	l.partitionCreate = fn
	return l
}

// WithCanaryProgression attaches the canary_progression tick
// runtime (issue #976 / ADR-122 / SAFE-RELEASES-A). cmd/meterd
// calls this when FAAS_CANARY_PROGRESSION_TOKEN is set so the
// goroutine has a service-account bearer to drive APID's atomic
// canary-advance endpoint with. nil disables the tick
// (Loop.Run skips the goroutine); the apid meterd surface stays
// unaffected. Mirrors WithProbe's nil-skip + env-gate pattern.
func (l *Loop) WithCanaryProgression(p *canary.Progression) *Loop {
	if p == nil {
		return l
	}
	l.canaryProgression = p
	return l
}

// WithQuietPauseRelease decides which accounts quiet_pause_unbilled = "on"
// subtracts paused seconds for (ADR-20261023171905): cmd/meterd passes the
// quiet_pause_unbilled platform flag. Without it on mode applies to every
// account.
func (l *Loop) WithQuietPauseRelease(released func(platformflags.Subject) bool) *Loop {
	l.quietPauseRelease = released
	return l
}

// WithSafeDeploy attaches the safedeploy orchestrator tick
// runtime (issue #976 / ADR-122 / SAFE-RELEASES-F). cmd/meterd
// calls this when FAAS_SAFEDEPLOY_TOKEN is set so the goroutine
// can stamp rollout transitions and route stuck-rollout recovery
// through APID's idempotent transaction. nil disables the tick
// (Loop.Run skips the goroutine). Mirrors
// WithCanaryProgression's nil-skip + env-gate pattern.
func (l *Loop) WithSafeDeploy(o *safedeploy.Orchestrator) *Loop {
	if o == nil {
		return l
	}
	l.safedeploy = o
	return l
}

// Run starts the six timers and blocks until ctx cancels or any timer
// errors out. Sampler / quota loop / stripe pusher / dunning /
// residency / alerts each log + continue on per-tick errors so a
// transient Postgres blip doesn't kill the daemon; only a context
// cancel returns cleanly.
// errors out. Sampler / quota loop / stripe pusher / dunning /
// residency / alerts each log + continue on per-tick errors so a
// transient Postgres blip doesn't kill the daemon; only a context
// cancel returns cleanly.
func (l *Loop) Run(ctx context.Context) error {
	// Sampler wiring (ADR-046, step 8): when WithEgress has
	// been called, use the 4-arg constructor so the per-tick
	// loop reads the egress adapters. When nil, fall through
	// to the legacy 3-arg path (writes 0/0 for both egress
	// columns — same observable behaviour as before PR-1).
	var sampler *Sampler
	if l.egress != nil {
		sampler = NewSamplerWithEgress(l.store, l.cpu, l.egress, l.now)
	} else {
		sampler = NewSampler(l.store, l.cpu, l.now)
	}
	sampler.WithRollSettle(api.MeterRollSettle)
	if l.cfg.InternalEgressUnbilled {
		sampler.WithInternalEgressUnbilled(true)
		l.log.Info("meter: internal egress unbilled (ADR-20261114100000)")
	}
	sampler.WithGatewayResponseEgress(l.cfg.GatewayResponseEgress)
	if mode, err := ParseQuietPauseMode(l.cfg.QuietPauseUnbilled); err != nil {
		l.log.Warn("meter: quiet pause billing stays off", "err", err)
	} else if mode != QuietPauseOff {
		sampler.WithQuietPause(mode, l.ops.Registry()).WithQuietPauseRelease(l.quietPauseRelease)
		l.log.Info("meter: quiet pause billing (ADR-20261023171905)", "mode", mode,
			"per_account_flag", l.quietPauseRelease != nil)
	}
	pusher := NewPusher(l.store, l.pusher, l.log, l.now, l.ops)
	if source, err := ParseUsageSource(l.cfg.BillingUsageSource); err != nil {
		// cmd/meterd refuses to start on an invalid value; a Loop built
		// another way keeps billing usage_minutes.
		l.log.Warn("meter: billing usage source stays usage_minutes", "err", err)
	} else {
		pusher.WithUsageSource(source)
		l.log.Info("meter: billing usage source (ADR-20261107105126)", "source", source)
	}
	finalLag := newUsageFinalLagGauge(l.ops.Registry())
	// One result slot per possible worker, including monitoring and delivery;
	// a cancelled Run must not strand workers trying to report their exit.
	errc := make(chan error, 14)
	go func() {
		errc <- l.runTicksImmediately(ctx, l.cfg.SampleInterval, func(c context.Context) error {
			// PR-A (ADR-060, issue #515): capture the
			// returned rows so the closure can emit
			// meterd_floor_applied_total{plan} once per
			// app whose SyntheticFloor bool is true. The
			// sampler stays free of ops; only this
			// closure emits — mirrors the
			// BillingCapExceededTotal precedent at
			// runQuotaOnce:325 (per-account loop, ops
			// emit inside the loop).
			observedAt := l.now().UTC()
			sampler.now = func() time.Time { return observedAt }
			pricingErr := l.recordFinancialPricing(c, observedAt)
			rows, err := sampler.SampleAndRoll(c)
			if err == nil {
				l.emitFloorApplied(c, rows)
				l.emitMeteredMB(c, rows)
			}
			// ADR-099 / issue #1184 Workstream A: job
			// sampler. Same 1m tick, after the app rows,
			// so a transient store hiccup never blocks
			// app billing. Returns are best-effort —
			// log-and-continue on error so the sample
			// tick keeps its existing failure surface
			// unchanged (the closure still returns the
			// app sample's err).
			_, jerr := sampler.SampleJobsAndRoll(c)
			if jerr != nil && l.log != nil {
				l.log.Warn("meter: job sampler tick failed",
					slog.String("err", jerr.Error()))
			}
			sampleErr := errors.Join(err, jerr)
			if first := sampler.FirstIncompleteMinute(); !first.IsZero() {
				finalLag.Set(observedAt.Sub(first).Seconds())
			}
			return errors.Join(sampleErr, pricingErr, l.recordFinancialSample(c, sampler, observedAt, sampleErr, pricingErr))
		}, "sample")
	}()
	go func() { errc <- l.runQuotaTicks(ctx) }()
	if l.financialBudgets {
		go func() {
			errc <- l.runTicksImmediately(ctx, l.cfg.SampleInterval, l.RunFinancialBudgetsOnce, "financial_budget_evaluation")
		}()
		go func() {
			errc <- l.runTicksImmediately(ctx, api.FinancialBudgetDeliveryInterval, l.RunFinancialBudgetDeliveriesOnce, "financial_budget_delivery")
		}()
	}
	go func() {
		errc <- l.runTicks(ctx, l.cfg.StripeInterval, func(c context.Context) error {
			return l.pushBillingOnce(c, pusher)
		}, "stripe")
	}()
	if l.dunning != nil {
		go func() {
			errc <- l.runTicks(ctx, l.cfg.DunningInterval,
				func(c context.Context) error { return l.dunning.RunOnce(c) },
				"dunning")
		}()
		// Billing review H17-4: tell subjects which apps their plan parks.
		// Runs with dunning, on the same interval.
		go func() {
			errc <- l.runTicks(ctx, l.cfg.DunningInterval, l.RunPlanFitNoticesOnce, "plan_fit_notices")
		}()
	}
	if l.residency != nil {
		go func() {
			errc <- l.runTicks(ctx, l.cfg.ResidencyInterval,
				func(c context.Context) error {
					_, err := l.residency.RunOnce(c)
					return err
				}, "residency")
		}()
	}
	if l.evaluator != nil {
		recoveries := make(chan struct{}, 1)
		go func() {
			errc <- l.runScheduledTicks(ctx, l.cfg.AlertEvalInterval,
				func(c context.Context, scheduled time.Time) error {
					_, err := l.evaluator.RunEvaluationAt(state.WithAlertObservationInterval(c, l.cfg.AlertEvalInterval), scheduled)
					select {
					case recoveries <- struct{}{}:
					default:
					}
					return err
				}, "alerts")
		}()
		go func() {
			ticker := time.NewTicker(l.cfg.AlertEvalInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					errc <- nil
					return
				case <-recoveries:
				case <-ticker.C:
				}
				l.runTick(ctx, func(c context.Context) error {
					l.evaluator.RunChannelRecoveries(c)
					return nil
				}, "alert_channel_recoveries")
			}
		}()
	}
	// ADR-098 PR-C: connection-aware upstream probe + partition
	// cron. cmd/meterd wires both drivers and gates their work on
	// the durable data-placement flag. The probe tick body calls Probe.Run which
	// fans out per-(host_redacted_hash, kind, port) dials up to
	// Probe.MaxConcurrent and writes one data_upstream_probes
	// row per (hash, region). The partition cron is a free-
	// function loop (PartitionCreateLoop in upstream_partitions.go)
	// — the loop just owns the ctx so a daemon shutdown stops
	// both ticks cleanly.
	if l.probe != nil {
		go func() {
			errc <- l.runTicks(ctx, l.cfg.UpstreamProbeInterval,
				func(c context.Context) error {
					_, err := l.probe.Run(c)
					return err
				}, "upstream_probe")
		}()
	}
	if l.partitionCreate != nil {
		go func() {
			errc <- l.runTicks(ctx, l.cfg.UpstreamPartitionCreateInterval,
				func(c context.Context) error {
					l.partitionCreate(c)
					return nil
				}, "upstream_part")
		}()
	}
	// Issue #976 / ADR-122 / SAFE-RELEASES-A: canary_progression
	// tick. Gated on WithCanaryProgression (set by cmd/meterd
	// when FAAS_CANARY_PROGRESSION_TOKEN is on — the token is the
	// apid-issued service-account credential the runtime uses to
	// drive the atomic canary-advance endpoint. When unwired, the
	// goroutine is skipped — a meterd without the token is a
	// meterd without the orchestrator's advancement authority,
	// and skipping silently is the right behaviour (the operator
	// will see the canary stuck in the dashboard and investigate
	// the token configuration).
	if l.canaryProgression != nil {
		go func() {
			errc <- l.runTicks(ctx, l.cfg.CanaryEvalInterval,
				func(c context.Context) error {
					_, err := l.canaryProgression.Once(c)
					return err
				}, "canary_progression")
		}()
	}
	// Issue #976 / ADR-122 / SAFE-RELEASES-F: safedeploy
	// orchestrator tick. Gated on WithSafeDeploy (set by
	// cmd/meterd when FAAS_SAFEDEPLOY_TOKEN is on). The
	// orchestrator stamps the rollout_state machine — pending
	// → rolling_out → complete — and escalates a 30-min stuck rollout
	// through APID's idempotent abort endpoint when wired. APID remains
	// the canonical owner of traffic redistribution and recovery audit
	// writes; pkg/canary owns canary_step + traffic_percent advances.
	if l.safedeploy != nil {
		go func() {
			errc <- l.runTicks(ctx, l.cfg.SafeDeployInterval,
				func(c context.Context) error {
					// SAFE-RELEASES-OBS PR-A: fold the per-tick
					// Stats struct into the daemon's wire.OpsMetrics
					// registry so the safedeploy_orchestrator_*
					// counters surface from boot. Pre-PR the Stats
					// lived only in the per-tick log line; operators
					// had no fleet-level view. IncOps is nil-safe
					// (Loop.ops is always non-nil but the test seam
					// builds Loop without one).
					stats, inFlight, err := l.safedeploy.Once(c)
					l.safedeploy.IncOps(l.ops, stats, inFlight, err)
					return err
				}, "safedeploy")
		}()
	}
	// Block until either ctx cancels or a hard error fires.
	select {
	case <-ctx.Done():
		return nil
	case err := <-errc:
		return err
	}
}

// runTicks is the shared timer driver. Per-tick errors are logged and
// swallowed so a transient backend hiccup doesn't kill meterd (spec §14
// hardening: metering must be self-healing). Every tick is observed via
// ops.Observe; lastTick records the most recent attempt for diagnostics and
// failures are retained separately so /healthz cannot report a failed billing
// pass as healthy.
func (l *Loop) runTicks(ctx context.Context, interval time.Duration, tick func(context.Context) error, name string) error {
	return l.runScheduledTicks(ctx, interval, func(ctx context.Context, _ time.Time) error {
		return tick(ctx)
	}, name)
}

func (l *Loop) runScheduledTicks(ctx context.Context, interval time.Duration, tick func(context.Context, time.Time) error, name string) error {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case scheduled := <-t.C:
			l.runTick(ctx, func(ctx context.Context) error { return tick(ctx, scheduled) }, name)
		}
	}
}

// runTicksImmediately runs the first pass during process startup, then uses
// the normal interval. The core sample loop uses this path so /readyz proves
// its dependencies without racing deployctl's one-minute readiness timeout.
// Maintenance loops keep runTicks' delayed-first-pass behavior.
func (l *Loop) runTicksImmediately(ctx context.Context, interval time.Duration, tick func(context.Context) error, name string) error {
	select {
	case <-ctx.Done():
		return nil
	default:
	}
	l.runTick(ctx, tick, name)
	return l.runTicks(ctx, interval, tick, name)
}

func (l *Loop) runTick(ctx context.Context, tick func(context.Context) error, name string) {
	start := time.Now()
	err := tick(ctx)
	l.ops.Observe(name, time.Since(start), err)
	// Keep the timestamp as the last attempt for backwards-compatible
	// diagnostics; lastTickErr separately makes the health verdict
	// distinguish an attempted-but-failed tick from a healthy one.
	l.recordTick(name, start, err)
	if err != nil {
		l.log.Warn("meter: "+name+" tick", "err", err)
	}
}

// runQuotaTicks walks every account once at startup and once per quota
// interval after that, applying the per-plan ladder. The first per-account
// error is logged + skipped
// (one bad account shouldn't stop the rest). Records the last tick
// timestamp under "quota" — separate from runTicks because quota sweeps
// a list rather than a single tick body.
//
// Observe is called with err=nil unconditionally: runQuotaOnce already
// logs and skips per-account failures, so there is no aggregate error
// to surface. Operators alerting on quota errors should scrape
// journald (the warn lines carry account_id + err); this is documented
// inline to make the silent counter explicit — a future
// meterd_quota_errors_total counter is in the survey follow-ups.
func (l *Loop) runQuotaTicks(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return nil
	default:
	}
	l.runQuotaTick(ctx)
	t := time.NewTicker(l.cfg.QuotaInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			l.runQuotaTick(ctx)
		}
	}
}

func (l *Loop) runQuotaTick(ctx context.Context) {
	start := time.Now()
	// A failed tick is recorded as one (ADR-20261104211412): this loop is what
	// stops Free accounts, applies the egress ceiling and records spend-cap
	// holds, so a tick that skipped them must reach the quota op metric, the
	// tick health and FaasMeterdQuotaFailing rather than look healthy.
	err := l.runQuotaOnce(ctx)
	l.ops.Observe("quota", time.Since(start), err)
	l.recordTick("quota", start, err)
}

// RunQuotaOnce is the test seam for the per-account quota loop. It
// runs a single tick of the quota sweep without spinning the ticker,
// so cap tests can pin the synthetic clock and assert the
// meterd_billing_cap_exceeded_total counter incremented. Production
// callers must use Run, which schedules runQuotaTicks on the
// configured QuotaInterval.
func (l *Loop) RunQuotaOnce(ctx context.Context) {
	_ = l.runQuotaOnce(ctx)
}

// RunQuotaTick is the test seam for one recorded quota tick: it runs the
// sweep and records its result as the production ticker does.
func (l *Loop) RunQuotaTick(ctx context.Context) { l.runQuotaTick(ctx) }

// RunAlertsOnce is the test seam for the alert-evaluator loop. It
// runs a single tick of the alert evaluator without spinning the
// ticker, so PR 4 unit tests can pin a synthetic clock and assert
// per-tick behaviour (claim won/lost, dispatch fired/skipped, state
// transition). Production callers must use Run, which schedules the
// alerts tick on the configured AlertEvalInterval.
//
// Returns the Stats from the evaluator's RunOnce (matching the
// pkg/alerts.Evaluator.RunOnce signature) so tests can pin
// per-evaluation counters (Fired, Delivered, Failed,
// SkippedDegraded, SkippedNoIdentity) without scraping the metrics
// registry.
func (l *Loop) RunAlertsOnce(ctx context.Context) (alerts.Stats, error) {
	if l.evaluator == nil {
		return alerts.Stats{}, nil
	}
	return l.evaluator.RunOnce(ctx)
}

// AlertsEvaluator is the thin facade pkg/meter uses to invoke
// pkg/alerts.Evaluator without taking a direct dependency on the
// package (preserves the layering: pkg/meter orchestrates timers;
// pkg/alerts implements the alert-rule evaluation policy). The
// single RunOnce method is what RunAlertsOnce + Run call.
//
// Defined here as an interface so a future PR can substitute a stub
// evaluator for unit tests that don't exercise the alert surface
// (mirrors the role of CPUSource, ScheddParker, etc).
type AlertsEvaluator = alerts.Evaluator

// runQuotaOnce is exposed to tests via the RunQuotaOnce thin wrapper
// below so the ticker doesn't have to spin. Production's only caller
// is runQuotaTicks.
//
// Issue #279 PR A: a per-account overage cap (`accounts.overage_cap_cents`,
// opt-in) is loaded once per tick (one round-trip). For each capped account
// the tick compares the month's combined billable overage, compute plus every
// live provider meter plus the live object-storage charge apid has billed
// (ADR-20261027093220), with the cap: at or past it the
// meterd_billing_cap_exceeded_total counter is incremented with the plan
// label and the account's spend cap hold is recorded for schedd, which knows
// only compute (ADR-20261026120843); below it the hold is cleared. The
// Free hard-stop / paid warning ladder runs for every account either way.
//
// Concurrency note: holds are recomputed from durable usage every tick, so
// two meterd replicas converge on the same row; a hold written for a cap the
// customer has since changed is ignored by schedd until the next tick.
//
// It returns an error when the sweep could not list the accounts, or when any
// account's usage read, spend-cap hold or enforcement failed: the rest still
// run, and the tick is recorded as failed (ADR-20261104211412).
func (l *Loop) runQuotaOnce(ctx context.Context) error {
	defer l.deliverSpendCapNotices(ctx)
	accounts, err := state.ListBillingResourceAccounts(ctx, l.store)
	if err != nil {
		l.log.Warn("meter: quota list_accounts", "err", err)
		return fmt.Errorf("meter: quota list accounts: %w", err)
	}
	var failures int
	var firstErr error
	failed := func(err error) {
		failures++
		if firstErr == nil {
			firstErr = err
		}
	}
	capCache, err := l.store.LoadAllOverageCapCents(ctx)
	if err != nil {
		// Fail-open: a transient read failure must not skip the
		// quota ladder. Log once and proceed with no caps.
		l.log.Warn("meter: overage cap load failed", "err", err)
		failed(fmt.Errorf("load spend caps: %w", err))
		capCache = map[string]int64{}
	}
	now := l.now()
	l.syncRealtimeEgress(ctx, now)
	elections := l.loadEgressOverageElections(ctx, accounts)
	for _, acct := range accounts {
		usages, err := MonthUsageForAccount(ctx, l.store, acct.ID, now)
		if err != nil {
			l.log.Warn("meter: quota usage_by_month", "account", acct.ID, "err", err)
			failed(fmt.Errorf("account %s usage: %w", acct.ID, err))
			continue
		}
		if capCents, ok := capCache[acct.ID]; ok && capCents >= 0 {
			if err := l.recordSpendCapHold(ctx, acct, now, capCents); err != nil {
				failed(fmt.Errorf("account %s spend cap hold: %w", acct.ID, err))
			}
		}
		used := MonthlyUsageGB(usages)
		if acct.Plan != api.PlanFree {
			delete(l.freePeriods, acct.ID)
		} else if CheckQuota(acct.Plan, used).Action != "" {
			used = l.freePeriodUsageGB(ctx, acct, now, used)
		}
		params := QuotaParams{Store: l.store, Notif: l.notif, Parker: l.parker, Mailer: l.mailer, Log: l.log, WarningRequested: l.quotaWarningRequested, WarningCommands: l.quotaWarningCommands,
			EgressBytes: MonthlyEgressBytes(usages), EgressCeilingBytes: EgressCeilingBytes(l.pusher, acct.Plan, elections[acct.ID], now)}
		if _, err := params.Enforce(ctx, acct, used, now); err != nil {
			// EnforceQuota already logged + skipped parked-instance failures;
			// only status/structural errors reach here.
			if errors.Is(err, state.ErrNotFound) {
				continue
			}
			l.log.Warn("meter: enforce_quota", "account", acct.ID, "err", err)
			failed(fmt.Errorf("account %s enforce: %w", acct.ID, err))
		}
	}
	if failures > 0 {
		return fmt.Errorf("meter: quota: %d failure(s), first: %w", failures, firstErr)
	}
	return nil
}

// realtimeEgressSyncer is the store side of syncRealtimeEgress.
type realtimeEgressSyncer interface {
	SyncRealtimeEgressUsage(ctx context.Context, now time.Time) (int64, error)
}

// syncRealtimeEgress meters the realtime bytes delivered since the last tick
// as each app's egress before the tick reads usage (ADR-20261104132753), so
// realtime fan-out reaches the egress ceiling and overage like an instance's
// bytes. A failure leaves them for the next tick.
func (l *Loop) syncRealtimeEgress(ctx context.Context, now time.Time) {
	syncer, ok := l.store.(realtimeEgressSyncer)
	if !ok {
		return
	}
	if _, err := syncer.SyncRealtimeEgressUsage(ctx, now); err != nil {
		l.log.Warn("meter: realtime egress sync failed", "err", err)
	}
}

// recordSpendCapHold compares the account's combined billable overage this
// UTC month with its cap and records or clears the hold schedd enforces
// (ADR-20261026120843). A read failure keeps the previous hold.
func (l *Loop) recordSpendCapHold(ctx context.Context, acct state.Account, now time.Time, capCents int64) error {
	monthCents, err := l.store.CurrentMonthOverageCents(ctx, acct.ID)
	if err != nil {
		l.log.Warn("meter: overage read failed", "account", acct.ID, "err", err)
		return err
	}
	meterCents, err := liveMeterOverageCents(ctx, l.store, l.pusher, acct, now, state.BillingMeterEgress)
	if err != nil {
		l.log.Warn("meter: secondary overage read failed", "account", acct.ID, "err", err)
		return err
	}
	// apid bills object storage in daily steps under the same cap
	// (ADR-20261027093220); a part cent counts as reached. A pending step's
	// reservation is an upper bound, not a charge, so it never parks.
	objectStorageCents, err := SpendCapObjectStorageCents(ctx, l.store, acct.ID, now)
	if err != nil {
		l.log.Warn("meter: object storage charge read failed", "account", acct.ID, "err", err)
		return err
	}
	// Managed PostgreSQL overage counts toward the cap too (billing review
	// 2026-11-13, R7-1), delivered the same way.
	databaseCents, err := SpendCapManagedPostgresCents(ctx, l.store, acct.ID, now)
	if err != nil {
		l.log.Warn("meter: managed postgres charge read failed", "account", acct.ID, "err", err)
		return err
	}
	// Paused sandbox storage too (ADR-20261122132055 §8 amendment 2).
	sandboxCents, err := SpendCapSandboxStorageCents(ctx, l.store, acct.ID, now)
	if err != nil {
		l.log.Warn("meter: sandbox storage charge read failed", "account", acct.ID, "err", err)
		return err
	}
	observed := saturatedAdd(saturatedAdd(saturatedAdd(saturatedAdd(monthCents, meterCents), objectStorageCents), databaseCents), sandboxCents)
	complimentary := false
	if capCents == 0 {
		if complimentary, err = state.IsComplimentaryAccount(ctx, l.store, acct.ID); err != nil {
			l.log.Warn("meter: complimentary read failed", "account", acct.ID, "err", err)
			return err
		}
	}
	holds, hasHolds := l.store.(state.SpendCapHoldStore)
	if !state.SpendCapReached(capCents, observed, complimentary) {
		if hasHolds {
			if err := holds.ClearSpendCapHold(ctx, acct.ID); err != nil {
				l.log.Warn("meter: clear spend cap hold failed", "account", acct.ID, "err", err)
				return err
			}
		}
		return nil
	}
	l.ops.BillingCapExceededTotal(string(acct.Plan))
	if !hasHolds {
		return nil
	}
	at := now.UTC()
	hold := state.SpendCapHold{AccountID: acct.ID, Month: time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC),
		CapCents: capCents, ObservedCents: observed, ReachedAt: now.UTC()}
	// The store atomically records the hold and its deduplicated notice.
	// Mail delivery is independent, so a crash or provider failure retries.
	if err := holds.PutSpendCapHold(ctx, hold); err != nil {
		l.log.Warn("meter: record spend cap hold failed", "account", acct.ID, "err", err)
		return err
	}
	return nil
}

// liveMeterOverageCents is the month's live overage on meter for the spend
// cap. Egress is what the month is billed by the egress hour rules
// (monthLiveEgressBilled): bytes sent in hours the overage election does not
// cover, or on Free, are not billed (ADR-20261103131742 amendment 2,
// ADR-20261104204500). A store that cannot read usage by hour keeps the
// older bound: the elected overage above the allowance.
func liveMeterOverageCents(ctx context.Context, store state.Store, provider billing.Provider, acct state.Account, now time.Time, meter state.BillingMeter) (int64, error) {
	policyProvider, ok := provider.(billing.MeterUsagePolicyProvider)
	if !ok {
		return 0, nil
	}
	policy, configured := policyProvider.MeterUsagePolicy(acct.Plan, meter)
	if !configured || policy.Mode != billing.MeterDeliveryLive {
		return 0, nil
	}
	if meter == state.BillingMeterEgress {
		// The egress the month is billed by the hour rules, the figure the
		// pusher's cap clamps reserve.
		billed, err := monthLiveEgressBilled(ctx, usageReader{store: store}, provider, acct, now, now)
		if !errors.Is(err, errNoHourlyUsage) {
			if err != nil {
				return 0, err
			}
			return billing.MeterUsageCents(policy, billed), nil
		}
	}
	monthStart := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	start := monthStart
	if policy.EffectiveFrom.After(start) {
		start = policy.EffectiveFrom
	}
	if meter != state.BillingMeterEgress {
		return 0, nil
	}
	// Only egress in hours the election covers is billed (ADR-20261104204500).
	election, err := billing.EgressOverageElectionFor(ctx, store, acct.ID)
	if err != nil || election.EnabledAt == nil {
		return 0, err
	}
	usages, err := store.UsageByHour(ctx, acct.ID, start, now.UTC())
	if err != nil {
		return 0, err
	}
	return billing.MeterUsageCents(policy, billing.ElectedEgressOverage(usages, policy.IncludedQuantity, election)), nil
}

// loadEgressOverageElections reads the egress overage elections of the
// quota tick's subjects in one query. A read failure keeps every ceiling in
// place for this tick: failing closed stops apps that elected, which a later
// tick undoes, while failing open would let unelected egress run past the
// allowance.
func (l *Loop) loadEgressOverageElections(ctx context.Context, accounts []state.Account) map[string]state.EgressOverageElection {
	reader, ok := l.store.(state.EgressOverageStore)
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(accounts))
	for _, acct := range accounts {
		ids = append(ids, acct.ID)
	}
	elections, err := reader.EgressOverageElections(ctx, ids)
	if err != nil {
		l.log.Warn("meter: egress overage elections load failed", "err", err)
		return nil
	}
	return elections
}

// emitFloorApplied (ADR-060, issue #515) groups the sampler's
// returned RolledRows by AppID, finds the apps that emitted at
// least one SyntheticFloor row, looks up each app's plan, and
// increments meterd_floor_applied_total{plan} once per affected
// (app, tick). One increment per app, not per synthetic row —
// the counter is the floor-applied cardinality, not the floor-
// volume cardinality. Missing-app / missing-account lookups
// degrade to "" (no panic; ops surface stays consistent).
//
// The (appID → plan) map is built once per call from
// ListAllAccounts (cheap; the quota tick already walks the full
// accounts list). A nil receiver ops is tolerated (mirrors the
// BillingCapExceededTotal accessor's nil-receiver contract).
func (l *Loop) emitFloorApplied(ctx context.Context, rows []RolledRow) {
	if l.ops == nil || len(rows) == 0 {
		return
	}
	floorApps := map[string]bool{}
	for _, r := range rows {
		if r.SyntheticFloor && !r.CatchUp {
			floorApps[r.AppID] = true
		}
	}
	if len(floorApps) == 0 {
		return
	}
	// accountID → plan: built from ListAllAccounts once per
	// tick (the quota tick already does this; the cost is
	// negligible against the AppendUsage volume). accountID
	// is fetched via ListAllApps; if that fails the floor
	// counter still increments with plan="" so the ops
	// surface never silently drops a metric row.
	accounts, err := state.ListBillingResourceAccounts(ctx, l.store)
	if err != nil {
		l.log.Warn("meter: floor emit list_accounts", "err", err)
		for range floorApps {
			l.ops.MeterdFloorAppliedTotal("")
		}
		return
	}
	accountPlan := make(map[string]api.Plan, len(accounts))
	for _, a := range accounts {
		accountPlan[a.ID] = a.Plan
	}
	apps, err := l.store.ListAllApps(ctx)
	if err != nil {
		l.log.Warn("meter: floor emit list_apps", "err", err)
		for range floorApps {
			l.ops.MeterdFloorAppliedTotal("")
		}
		return
	}
	appAccount := make(map[string]string, len(apps))
	for _, a := range apps {
		appAccount[a.ID] = meterAppSubject(a, accountPlan)
	}
	for appID := range floorApps {
		acctID, ok := appAccount[appID]
		if !ok {
			l.ops.MeterdFloorAppliedTotal("")
			continue
		}
		l.ops.MeterdFloorAppliedTotal(string(accountPlan[acctID]))
	}
}

// emitMeteredMB (M-2 / ADR-137 §Decision 1) walks the sampler's
// returned RolledRows and accumulates MB-seconds onto
// metered_mb_seconds_total{mode,plan} per live row. The counter
// is cumulative MB-seconds (NOT row count) so dashboards query
// rate(_total[5m]) and reconcile 1:1 with usage_minutes.
// SyntheticFloor rows contribute too — the per-app floor IS
// billable usage and the dashboard must count it in the
// mode label, even though it has no backing instance. Mirror
// is filtered upstream by the sampler and never reaches this
// closure.
//
// Plan stamping is delegated to Sampler.SampleAndRoll — each
// row carries its account's plan at construction time, so the
// closure has no DB work. A nil receiver ops is tolerated (the
// accessor is nil-safe), and rows with empty Plan fall through
// to "free" via OpsMetrics.MeteredMBSecondsTotal's empty-mode
// fallback.
func (l *Loop) emitMeteredMB(ctx context.Context, rows []RolledRow) {
	if l.ops == nil || len(rows) == 0 {
		return
	}
	for _, r := range rows {
		// A caught-up row (H5-55) may repeat a row an earlier, failed
		// tick already wrote and counted.
		if r.CatchUp {
			continue
		}
		mode := r.Mode
		if mode == "" {
			mode = "normal"
		}
		l.ops.MeteredMBSecondsTotal(mode, r.Plan, r.MBSeconds)
	}
}

// recordTick publishes the last attempt and its result atomically. A failed
// retry must never briefly clear the previous failure for health readers.
func (l *Loop) recordTick(name string, at time.Time, err error) {
	l.lastTickMu.Lock()
	defer l.lastTickMu.Unlock()
	l.lastTick[name] = at
	if err == nil {
		delete(l.lastTickErr, name)
	} else {
		l.lastTickErr[name] = err.Error()
	}
}

// LastTick returns the wall-clock time the named tick body last completed.
// ok=false means the tick has never fired. Read-mostly path;
// the RWMutex lets /healthz probes go lock-free against the writers in
// the common case.
func (l *Loop) LastTick(name string) (time.Time, bool) {
	l.lastTickMu.RLock()
	defer l.lastTickMu.RUnlock()
	t, ok := l.lastTick[name]
	return t, ok
}

// HasPlan is a tiny convenience exposed so cmd/meterd's wire-up can
// gate paid-only behavior on the plan literal without re-importing api.
// Tests use it to assert "Free plan was treated as Free" without
// inspecting the full account struct.
//nolint:unused // exposed for downstream callers; not used inside pkg/meter
// (helper functions intentionally removed — see commit history if needed)

// WithQuotaWarnings adds the private daily warning handoff without granting
// meterd mail-body encryption or generic send authority.
func (l *Loop) WithQuotaWarnings(requested func() bool, commands QuotaWarningCommands) *Loop {
	l.quotaWarningRequested, l.quotaWarningCommands = requested, commands
	return l
}
