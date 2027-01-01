// Package alerts is the meterd-side evaluator that fires customer-
// configured alert rules (issue #396 / ADR-045). The package is
// deliberately split off pkg/meter so pkg/meter stays a pure tick
// scheduler and the alert logic can be unit-tested without spinning
// the full daemon timer set.
//
// The Evaluator is the single goroutine that wakes every
// FAAS_ALERT_EVAL_INTERVAL (default 60 s), walks
// `state.Store.ListEnabledAlertRules`, fetches the metric for each
// rule via pkg/appmetrics (Prometheus) or pkg/state.CountFailedInvocationsSince
// (Postgres), and dispatches a signed webhook via pkg/webhookout when
// the comparison fires.
//
// # Concurrency model
//
// Single meterd process today → no two evaluators race on
// ClaimAlertFire per rule. A future meterd-replica deploy relies on
// the `alert_deliveries.idempotency_key` UNIQUE constraint as the
// load-bearing dedupe (migrations/00062). Documented in ADR-045.
//
// pkg/webhookout.Dispatcher is concurrency-unsafe (see the type's
// doc comment); the evaluator serialises calls via a sync.Mutex
// owned by the daemon wiring so a future replica that distributes
// evaluation across multiple goroutines still respects the
// dispatcher's contract.
package alerts

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appmetrics"
	"github.com/onebox-faas/faas/pkg/audit"
	"github.com/onebox-faas/faas/pkg/pagerduty"
	"github.com/onebox-faas/faas/pkg/releasemetrics"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

// AlertSecretNamespace is the secretbox namespace stamped onto every
// alert-rule webhook secret. apid seals with it (cmd/apid
// alertRuleSecretSealLabel references this constant) and the evaluator
// asserts it on open, so a seal from another namespace fails closed instead
// of being treated as a live alert secret.
//
// apid sealed with "alert_rule_secret" while this constant said "alert_rule",
// and every test sealed with this constant directly, never through apid. As a
// result every customer alert webhook failed "namespace mismatch:
// alert_rule_secret" on production-us. The value now matches what apid has
// always written, so existing rules deliver without being re-created.
const AlertSecretNamespace = "alert_rule_secret"

// legacyAlertSecretNamespace is the namespace the evaluator used to expect.
// Only tests and fixtures sealed with it; it stays accepted so those seals
// still open.
const legacyAlertSecretNamespace = "alert_rule"

// Store is the narrow Store surface Evaluator depends on. Defined
// here so pkg/alerts does not import pkg/state's full 200+ method
// surface and so unit tests can stub it directly with a small fake.
//
// The methods mirror state.Store with identical semantics; the only
// reason they aren't `state.Store` is so we don't drag in
// pkg/state's full interface when the evaluator needs only
// alert-specific reads and transitions.
type Store interface {
	MCPTaskPromotionHoldAgeSeconds(ctx context.Context, accountID, appID string, at time.Time) (float64, error)
	ListEnabledAlertRules(ctx context.Context) ([]state.AlertRule, error)
	AlertRuleByID(ctx context.Context, id string) (state.AlertRule, error)
	AppByID(ctx context.Context, id string) (state.App, error)
	CountFailedInvocationsSince(ctx context.Context, accountID, appID string, source state.InvocationSource, since time.Time) (int, error)
	// Issue #1233 / ADR-123 — 5 new metric cases learn these:
	CountFailedDeploymentsSince(ctx context.Context, accountID, appID string, since time.Time) (int, error)
	WasInvokedSuccessfullySince(ctx context.Context, accountID, appID string, since time.Time) (bool, error)
	MTDSpendEurCents(ctx context.Context, accountID string) (int64, error)
	MinCertExpiryForApp(ctx context.Context, accountID, appID string) (int64, error)
	CountNewErrorFingerprintsSince(ctx context.Context, accountID, appID string, since time.Time) (int, error)
	ColdWakeRatePctSince(ctx context.Context, accountID, appID string, since time.Time) (float64, error)
	DailyCostCents(ctx context.Context, accountID, appID string, day time.Time) (int64, error)
	CountFailedCertIssuancesSince(ctx context.Context, accountID, appID string, since time.Time) (int, error)
	ListCustomMetrics(ctx context.Context, appID string) ([]state.CustomMetric, error)
	ClaimAlertFire(ctx context.Context, ruleID, idempotencyKey string, payload []byte, observed float64, at time.Time) (deliveryID string, won bool, recipients state.AlertFireRecipients, err error)
	SetAlertRuleState(ctx context.Context, ruleID string, to state.AlertState, at time.Time) (changed bool, err error)
	SetAlertRuleLastEvaluated(ctx context.Context, ruleID string, at time.Time) error
	RecordAlertDelivery(ctx context.Context, d state.AlertDelivery) (state.AlertDelivery, error)
	UpdateAlertDeliveryStatus(ctx context.Context, id string, status state.AlertDeliveryStatus, attempt int, statusCode int, lastErr string, deliveredAt *time.Time) error
	ListAlertDeliveriesForRule(ctx context.Context, ruleID string, limit int, includeTest bool) ([]state.AlertDelivery, error)
}

// Dispatcher is the narrow surface the evaluator calls. The
// production pkg/webhookout.Dispatcher satisfies it directly; the
// evaluator's unit tests inject a recording fake.
type Dispatcher interface {
	Dispatch(ctx context.Context, target webhookout.Target, evt webhookout.Event) webhookout.Result
}

// ActionExecutor is the narrow surface the evaluator calls when an
// alert rule's action column ≠ 'webhook'. The production impl is
// pkg/safedeploy.ActionDispatcher (commit 5 of SAFE-RELEASES Mega
// #2); unit tests inject a recording fake that captures
// (rule, observed, at) for assertion.
//
// The fan-out boundary is intentional: pkg/alerts has zero
// dependency on pkg/safedeploy (the safe-deploy orchestrator would
// re-introduce the meterd → apid writer race the evaluator was
// designed to avoid). The action surface here is the only seam
// that crosses the boundary, and Execute is the only method — the
// evaluator never calls pkg/safedeploy.Orchestrator directly.
//
// Concurrency: Execute must be safe for concurrent use. The evaluator
// calls it from the accounts it evaluates in parallel, one call at a time
// per account (ADR-20261109153000). pkg/safedeploy.ActionDispatcher is
// safe: its only side-effect is a single HTTP call into apid.
type ActionExecutor interface {
	Execute(ctx context.Context, rule state.AlertRule, observed float64, at time.Time) error
}

// ClaimedActionExecutor can address an action by its committed alert fire ID.
// APID also sweeps this durable outbox when the callback never runs.
type ClaimedActionExecutor interface {
	ExecuteClaimed(context.Context, state.AlertRule, string, float64, time.Time) error
}

// Ops is the narrow counter surface the evaluator increments.
// Defined here so the unit tests can pass a stub; the production
// pkg/wire.OpsMetrics satisfies it.
type Ops interface {
	AlertEvalSkippedDegradedTotal() (inc func())
	AlertEvalFiredTotal() (inc func())
	AlertDeliveryAttemptsTotal(outcome string) (inc func())
	// AlertActionExecutedTotal (issue #976 / ADR-122 /
	// SAFE-RELEASES-B) bumps the in-process-action counter — the
	// 'fan-out beyond webhook' signal. Labelled by action ∈
	// {rollback, demote, promote}. Closed vocabulary; unknown
	// actions drop to a no-op closure.
	AlertActionExecutedTotal(action string) (inc func())
	// SetAlertEvaluatorEnabled stamps the alert-evaluator-enabled
	// gauge. The Evaluator calls this once at construction (and again
	// whenever the boot identity changes) so /healthz and the
	// §12 self-healing alert can tell "evaluator wired?" without
	// scraping the full metric set.
	SetAlertEvaluatorEnabled(enabled bool)
}

// Evaluator wires the dependencies RunOnce needs. The struct is
// intentionally small so a future PR can add per-rule filtering or
// per-account parallelism without reshaping the public surface.
type Evaluator struct {
	pagerDuty  *pagerduty.Client
	store      Store
	promQL     appmetrics.PromQL // nil = Prometheus unreachable; degraded path
	audit      *audit.Auditor
	identity   func() *agekey.Identity // nil = meterd can't unseal; skip with warn
	identities func() []*agekey.Identity
	dispatch   Dispatcher
	// actionExec (issue #976 / ADR-122 / SAFE-RELEASES-B) is the
	// in-process action fan-out surface. Nil-coerced at
	// construction so the evaluator's behaviour is the same on
	// pre-B meterd builds — a rule with action='webhook' (the
	// default) skips the call site entirely, and a rule with
	// action='rollback'/'demote'/'promote' just becomes a no-op
	// when actionExec is nil (log warn, Stats.ActionSkipped++).
	// Mutable via SetActionExec so cmd/meterd's two-tap wiring
	// (buildEvaluator → buildSafeDeployOrchestrator) doesn't
	// require a refactor to thread the value through every
	// constructor. Guarded by actionExecMu so a tick in flight
	// reads a coherent value.
	actionExecMu sync.RWMutex
	actionExec   ActionExecutor
	newSigner    func(secret []byte) *webhookout.Signer
	now          func() time.Time
	log          *slog.Logger
	ops          Ops

	// testSendsPrunedAt is when RunTestSendsOnce last pruned abandoned test
	// sends (ADR 20261022111812).
	testSendsPrunedAt time.Time

	// channels and its companions deliver to ADR-749 notification
	// channels; nil disables channel delivery.
	channels         ChannelSender
	channelOutcome   func(kind, outcome string)
	dashboardBaseURL string
	// logContextReleased decides, per account, whether fires carry the
	// ADR-20261022172052 log context; nil means never.
	logContextReleased func(ctx context.Context, accountID, appID string) bool
	// spend reads account_spend_eur's month to date (SetSpend); nil reads
	// the store's compute overage.
	spend SpendCents
	// releaseMetrics counts release notice deliveries; nil records nothing.
	releaseMetrics *releasemetrics.Metrics

	// Per-account evaluation (ADR-20261028101615); see accounts.go.
	release       func(ctx context.Context, accountID string) RuleRelease
	ruleOutcome   func(reason string, n int)
	ruleLimits    RuleLimits // ADR-20261104142830; nil = no plan caps
	workers       int
	accountBudget time.Duration
	resumeMu      sync.Mutex
	resume        map[string]string // account → rule its next tick starts with
	// fireRetries are the fires channels did not take (ADR-20261109153000).
	fireRetries fireRetries
	// lastPurge is when RunOnce last purged expired deliveries
	// (ADR-20261029203000); RunOnce runs on one goroutine.
	lastPurge time.Time

	// anomaly shares ADR-744 baselines across rules in the current tick.
	anomaly anomalyState
}

// SetActionExec (issue #976 / ADR-122 / SAFE-RELEASES-B) swaps
// the in-process action executor. cmd/meterd calls this once
// at startup, after building both the evaluator (which doesn't
// know about pkg/safedeploy) and the ActionDispatcher (which
// doesn't know about pkg/alerts). The setter is the seam
// between the two. A nil arg is honoured (clears the surface
// back to the webhook-only path).
//
// Concurrency: the setter takes the write lock; runAction
// reads under the read lock so a mid-tick swap is safe.
func (e *Evaluator) SetActionExec(ae ActionExecutor) {
	if e == nil {
		return
	}
	e.actionExecMu.Lock()
	e.actionExec = ae
	e.actionExecMu.Unlock()
}

// getActionExec reads the current ActionExecutor under the read
// lock. Returns nil if none is wired.
func (e *Evaluator) getActionExec() ActionExecutor {
	if e == nil {
		return nil
	}
	e.actionExecMu.RLock()
	ae := e.actionExec
	e.actionExecMu.RUnlock()
	return ae
}

// EvaluatorOptions is the constructor input. Every field has a
// non-zero default except store (the only required dependency).
type EvaluatorOptions struct {
	PagerDutyHTTPClient *http.Client
	Store               Store
	PromQL              appmetrics.PromQL
	Audit               *audit.Auditor
	Identity            func() *agekey.Identity
	// Identities is the rotation-overlap accessor (issue #316 /
	// ADR-057): multi-identity slice from secretbox.LoadHostKeys(dir).
	// Pre-rotation: length 1 (just the current). During the 30-day
	// overlap window: length 2 ([current, previous]). nil means
	// "not wired" — the evaluator falls back to Identity for
	// backward compat.
	Identities func() []*agekey.Identity
	Dispatcher Dispatcher
	// ActionExec (issue #976 / ADR-122 / SAFE-RELEASES-B) is the
	// in-process action fan-out. Nil = the surface is disabled;
	// rules with action='rollback'/'demote'/'promote' will be
	// log-warned and Stats.ActionSkipped will increment instead
	// of executing the side-effect. The meterd wiring is the
	// canonical site that sets this — the production impl is
	// pkg/safedeploy.ActionDispatcher.
	ActionExec ActionExecutor
	NewSigner  func(secret []byte) *webhookout.Signer
	Now        func() time.Time
	Log        *slog.Logger
	Ops        Ops
	// Channels delivers to ADR-749 notification channels (Slack,
	// PagerDuty, email); nil disables channel delivery.
	Channels ChannelSender
	// ChannelOutcome observes each channel delivery (kind, outcome) for
	// the meterd_alert_channel_deliveries_total counter. Optional; called
	// concurrently, so it must be safe for concurrent use.
	ChannelOutcome func(kind, outcome string)
	// DashboardBaseURL ("https://gregale.dev") links notifications to the
	// app dashboard; empty omits the link.
	DashboardBaseURL string
	// ReleaseMetrics counts release approval and schedule notice
	// deliveries; nil records nothing.
	ReleaseMetrics *releasemetrics.Metrics
	// Workers and AccountTickBudget override AlertEvaluationWorkers and
	// AlertAccountTickBudget (ADR-20261028101615); zero keeps the default.
	Workers           int
	AccountTickBudget time.Duration
}

// NewEvaluator returns a wired Evaluator. nil-coerced dependencies
// collapse to safe no-op equivalents (mirrors the convention in
// pkg/meter.NewLoop) so a future cmd/meterd caller doesn't have to
// thread test doubles through every constructor.
func NewEvaluator(o EvaluatorOptions) *Evaluator {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.NewSigner == nil {
		o.NewSigner = webhookout.NewSigner
	}
	if o.Dispatcher == nil {
		o.Dispatcher = webhookout.NewDispatcher(webhookout.DispatcherOptions{})
	}
	e := &Evaluator{
		store:      o.Store,
		promQL:     o.PromQL,
		audit:      o.Audit,
		identity:   o.Identity,
		pagerDuty:  pagerduty.New(o.PagerDutyHTTPClient),
		identities: o.Identities,
		dispatch:   o.Dispatcher,
		newSigner:  o.NewSigner,
		now:        o.Now,
		log:        o.Log,
		ops:        o.Ops,

		channels:         verifiedEmailSender(o.Channels, o.Store),
		channelOutcome:   o.ChannelOutcome,
		dashboardBaseURL: o.DashboardBaseURL,
		releaseMetrics:   o.ReleaseMetrics,
		workers:          cmp.Or(o.Workers, api.AlertEvaluationWorkers),
		accountBudget:    cmp.Or(o.AccountTickBudget, api.AlertAccountTickBudget),
	}
	if o.ActionExec != nil {
		e.actionExec = o.ActionExec
	}
	// Stamp the alert-evaluator-enabled gauge at construction. The
	// gauge is "wired iff identity is non-nil" — without the host.age
	// identity, the evaluator can list rules but cannot unseal
	// webhook secrets, so it is operationally disabled (MED-4). A
	// future cmd/meterd that can swap the identity mid-process would
	// call SetAlertEvaluatorEnabled directly; today the boot-time
	// decision is final. Nil-coerced: unit tests that pass Ops=nil
	// (no metrics) keep working — the interface already nil-coerces
	// at the call sites.
	if e.ops != nil {
		e.ops.SetAlertEvaluatorEnabled(o.Identity != nil)
	}
	return e
}

// Stats is the per-tick observability summary. Counters in
// pkg/wire.OpsMetrics cover the dashboard panel; Stats is the
// per-tick contract RunOnce returns so tests can pin per-tick
// behaviour without scraping the registry.
type Stats struct {
	Evaluated           int // rules walked this tick (enabled list)
	Fired               int // rules that crossed the threshold
	Delivered           int // rules whose dispatch returned 2xx
	Failed              int // rules whose dispatch hit a terminal/retry-exhausted state
	SkippedDegraded     int // rules skipped because Prometheus returned a degraded source
	SkippedInsufficient int // target-signal rules without enough selected failures
	SkippedNoIdentity   int // rules skipped because FAAS_HOST_AGE_IDENTITY_PATH was unset
	// ActionExecuted (issue #976 / ADR-122 / SAFE-RELEASES-B) is
	// the count of in-process actions (rollback / demote / promote)
	// that landed on the rule's target deployment. Distinct from
	// Delivered (which counts the legacy webhook fan-out).
	ActionExecuted int
	// ActionFailed counts in-process actions whose Execute
	// returned a non-nil error. Per CLAUDE.md ownership rules the
	// error is warn-logged + swallowed — the webhook path keeps
	// firing even when the action path is broken.
	ActionFailed int
	// ActionSkipped counts rules whose action='rollback'/'demote'/
	// 'promote' but ActionExec is nil (ActionExec was never wired
	// by cmd/meterd). The webhook fan-out still fires; the side-
	// effect just doesn't happen.
	ActionSkipped int
	// ReleaseApprovalNotices counts release approval events delivered to at
	// least one channel this tick (ADR-20261020085706).
	ReleaseApprovalNotices int
	// Deferred counts rules left for the next tick because their account
	// spent its AlertAccountTickBudget (ADR-20261028101615).
	Deferred int
	// SkippedNotReleased counts rules not evaluated because the account's
	// plan or capability flags no longer cover them (ADR-20261028101615).
	SkippedNotReleased int
	// SkippedOverPlanLimit counts rules past the plan's per-app or
	// per-account cap, kept from a bigger plan (ADR-20261104142830).
	SkippedOverPlanLimit int
	// ResolvesDelivered and ResolvesFailed count resolve events sent to the
	// webhooks of rules that asked for them (ADR-20261029203000).
	ResolvesDelivered, ResolvesFailed int
	// DeliveriesPurged counts deliveries deleted past their retention.
	DeliveriesPurged int64
	// ChannelResolvesRetried and ChannelResolvesAbandoned count recovery
	// notices re-sent to channels that had not taken them, and those given
	// up after AlertChannelResolveRetryWindow (ADR-20261031144636).
	ChannelResolvesRetried, ChannelResolvesAbandoned int
	// ChannelFiresRetried counts fires re-sent to channels that had not
	// taken them while their rule was still firing (ADR-20261109153000).
	ChannelFiresRetried int
	// StoodDown counts rules whose episode ended without them recovering:
	// disabled, no longer covered, or their app deleted
	// (ADR-20261104142830). ChannelStandDownsDelivered and
	// ChannelStandDownsAbandoned count the recovery notices those episodes
	// (and deleted rules') owed channels: sent, and given up.
	StoodDown                                              int
	ChannelStandDownsDelivered, ChannelStandDownsAbandoned int
}

// add sums the per-rule counters of an account's tick into s; Evaluated and
// ReleaseApprovalNotices are set once per tick by RunOnce.
func (s *Stats) add(o Stats) {
	s.Fired += o.Fired
	s.Delivered += o.Delivered
	s.Failed += o.Failed
	s.SkippedDegraded += o.SkippedDegraded
	s.SkippedInsufficient += o.SkippedInsufficient
	s.SkippedNoIdentity += o.SkippedNoIdentity
	s.ActionExecuted += o.ActionExecuted
	s.ActionFailed += o.ActionFailed
	s.ActionSkipped += o.ActionSkipped
	s.Deferred += o.Deferred
	s.SkippedNotReleased += o.SkippedNotReleased
	s.SkippedOverPlanLimit += o.SkippedOverPlanLimit
	s.ResolvesDelivered += o.ResolvesDelivered
	s.ResolvesFailed += o.ResolvesFailed
	s.StoodDown += o.StoodDown
	s.ChannelResolvesRetried += o.ChannelResolvesRetried
	s.ChannelResolvesAbandoned += o.ChannelResolvesAbandoned
	s.ChannelStandDownsDelivered += o.ChannelStandDownsDelivered
	s.ChannelStandDownsAbandoned += o.ChannelStandDownsAbandoned
}

// RunOnce walks the enabled alert-rule list once and applies the
// per-rule evaluation. Returns Stats so callers can log per-tick
// summaries; the errors are warn-logged at the call site and never
// propagate (matching the convention in pkg/meter.Loop.runTicks —
// a transient backend hiccup must not kill meterd).
//
// The function is safe to call from a single goroutine. cmd/meterd
// wires one Evaluator per daemon. Within a tick, accounts are evaluated
// in parallel and each account's rules in order (accounts.go).
func (e *Evaluator) RunOnce(ctx context.Context) (Stats, error) {
	now := e.now()
	return e.runOnce(ctx, now, now, true)
}

// RunOnceAt uses the scheduled tick time for anomaly queries. Other alert
// timing, including cooldowns and notification timestamps, uses the clock.
func (e *Evaluator) RunOnceAt(ctx context.Context, scheduled time.Time) (Stats, error) {
	return e.runOnce(ctx, scheduled, e.now(), true)
}

// RunEvaluationAt evaluates the scheduled window while a separate worker
// processes channel recoveries. Meterd uses this to keep its evaluation clock
// independent of notification providers.
func (e *Evaluator) RunEvaluationAt(ctx context.Context, scheduled time.Time) (Stats, error) {
	return e.runOnce(ctx, scheduled, e.now(), false)
}

func (e *Evaluator) runOnce(ctx context.Context, scheduled, now time.Time, sendChannelRecoveries bool) (Stats, error) {
	var stats Stats

	rules, err := e.store.ListEnabledAlertRules(ctx)
	if err != nil {
		// Per-tick failures log + return; the loop's outer tick
		// driver records the err in lastTick + ops.Observe so the
		// operator can correlate.
		e.log.Warn("alerts: list enabled rules", "err", err)
		return stats, fmt.Errorf("alerts: list enabled: %w", err)
	}
	stats.Evaluated = len(rules)
	// Resume committed breach notifications within their account's work.
	// A healthy tick can then settle its incident without blocking other accounts.
	pending := e.dueDeferredAlertFires(ctx, now, true)
	e.anomaly.begin(scheduled)
	webhookStandDowns := e.startWebhookStandDowns(ctx, now)

	accounts := groupByAccount(rules, pending)
	for _, account := range e.evalAccounts(state.WithAlertObservationSchedule(ctx, scheduled), accounts, now) {
		stats.add(account)
	}
	overLimits := make(map[string]bool)
	for _, account := range accounts {
		for id := range account.overLimits {
			overLimits[id] = true
		}
	}
	e.warmAnomalyBaselines(ctx)
	e.recordRuleOutcomes(stats)
	if err := ctx.Err(); err != nil {
		return stats, err
	}
	// Record every readiness observation before any readiness transport wait.
	// Other evaluators can continue recording while this worker owns a lease.
	for _, rule := range rules {
		if string(rule.Metric) == api.MetricMCPReadinessUnhealthy {
			if err := ctx.Err(); err != nil {
				return stats, err
			}
			e.retryMCPReadinessIncident(ctx, rule, e.now(), &stats)
		}
	}
	stats.ReleaseApprovalNotices = e.deliverReleaseApprovalEvents(ctx, e.now())
	e.standDownStranded(ctx, e.now(), &stats)
	if sendChannelRecoveries {
		stats.add(e.RunChannelRecoveries(ctx))
	}
	stats.add(<-webhookStandDowns)
	dueAt := e.now()
	e.deliverDeferredAlertFires(ctx, dueAt, &stats, e.dueDeferredAlertFires(ctx, dueAt, false), overLimits)
	stats.ChannelFiresRetried += e.retryChannelFires(ctx, e.now())
	stats.DeliveriesPurged = e.purgeDeliveries(ctx, e.now())
	return stats, nil
}

// purgeDeliveries deletes deliveries past AlertDeliveryRetentionDays, once
// per AlertDeliveryPurgeInterval and in bounded batches (ADR-20261029203000).
// A failure is logged and retried at the next interval.
func (e *Evaluator) purgeDeliveries(ctx context.Context, now time.Time) int64 {
	purger, ok := e.store.(state.AlertDeliveryPurger)
	if !ok || now.Sub(e.lastPurge) < api.AlertDeliveryPurgeInterval {
		return 0
	}
	e.lastPurge = now
	cutoff := now.Add(-api.AlertDeliveryRetentionDays * 24 * time.Hour)
	var purged int64
	for range api.AlertDeliveryPurgeBatches {
		n, err := purger.PurgeAlertDeliveriesBefore(ctx, cutoff, api.AlertDeliveryPurgeBatch)
		if err != nil {
			e.log.Warn("alerts: purge expired deliveries", "err", err)
			return purged
		}
		purged += n
		if n < api.AlertDeliveryPurgeBatch {
			break
		}
	}
	e.purgeDeletedRuleEpisodes(ctx, cutoff)
	return purged
}

// purgeDeletedRuleEpisodes deletes deleted rules' episodes resolved before
// cutoff, and their notes, in the same bounded batches (ADR-20261030214500).
func (e *Evaluator) purgeDeletedRuleEpisodes(ctx context.Context, cutoff time.Time) {
	purger, ok := e.store.(state.AlertEpisodePurger)
	if !ok {
		return
	}
	for range api.AlertDeliveryPurgeBatches {
		n, err := purger.PurgeDeletedRuleEpisodesBefore(ctx, cutoff, api.AlertDeliveryPurgeBatch)
		if err != nil {
			e.log.Warn("alerts: purge deleted rules' episodes", "err", err)
			return
		}
		if n < api.AlertDeliveryPurgeBatch {
			return
		}
	}
}

// evalRule evaluates a single rule. The body is split out so the
// top-level RunOnce loop reads as a sequence of intents without
// sprawling into the comparison / dispatch logic.
//
// Per-rule errors are warn-logged and swallowed (Stats surface the
// shape of the tick). The only error that propagates is a context
// cancellation — every other failure is observation, not load-
// bearing for the next tick.
func (e *Evaluator) evalRule(ctx context.Context, rule state.AlertRule, now time.Time, stats *Stats) {
	if rule.ObserveOnly {
		e.evalObserveOnly(ctx, rule, now, stats)
		return
	}
	var readiness []api.MCPReadinessMonitorStatus
	if string(rule.Metric) == api.MetricMCPReadinessUnhealthy {
		ctx, readiness = e.withMCPReadiness(ctx, rule)
	}
	var health *api.MCPConnectionHealthSnapshot
	if api.IsMCPConnectionHealthMetric(string(rule.Metric)) {
		ctx, health = e.withMCPConnectionHealth(ctx, rule)
	}
	var catalog *api.MCPCatalogMonitorSignal
	if api.IsMCPCatalogMonitorMetric(string(rule.Metric)) {
		ctx, catalog = e.withMCPCatalogSignal(ctx, rule)
	}
	var convergence *api.MCPPolicyConvergenceSnapshot
	if api.IsMCPPolicyConvergenceMetric(string(rule.Metric)) {
		ctx, convergence = withMCPPolicyConvergenceSnapshot(ctx, e.store, rule)
	}
	// Reading the value gets AlertObserveBudget (ADR-20261028101615); a
	// read cut short is degraded like any other failed read.
	octx, cancel := context.WithTimeout(ctx, api.AlertObserveBudget)
	var observed float64
	var comparisonResult bool
	var skipReason string
	var baseline anomalyBaseline
	isAnomaly := api.IsAnomalyAlertComparison(string(rule.Comparison))
	var anomalyEvidence api.AlertAnomalyEvaluation
	if isAnomaly {
		result := e.observeAnomaly(octx, rule)
		observed, comparisonResult, skipReason, baseline = result.value, result.fires, result.skip, result.baseline
		anomalyEvidence = result.evidence
	} else {
		observed, comparisonResult, skipReason = e.observe(octx, rule)
	}
	cancel()
	var recoveryStore state.AlertAnomalyRecoveryStore
	if isAnomaly {
		var ok bool
		recoveryStore, ok = e.store.(state.AlertAnomalyRecoveryStore)
		if !ok {
			e.log.Warn("alerts: anomaly recovery storage unavailable", "rule", rule.ID)
			return
		}
		if rule.RecoveryConfirmationChecks == api.AnomalyReplayRecoveryChecks && !comparisonResult &&
			skipReason == "" && rule.State != state.AlertStateOk {
			open := rule.State == state.AlertStateFiring
			if !open {
				var err error
				open, err = recoveryStore.AlertRuleEpisodeOpen(ctx, rule.ID)
				if err != nil {
					e.log.Warn("alerts: read episode for recovery confirmation", "rule", rule.ID, "err", err)
					return
				}
			}
			if open {
				anomalyEvidence = state.ConfirmAlertAnomalyRecovery(rule, anomalyEvidence)
			}
		}
	}
	var cooldownUntil time.Time
	if isAnomaly && comparisonResult {
		cooldownUntil = e.repeatNotificationCooldownUntil(ctx, rule, now)
		if cooldownUntil.IsZero() {
			anomalyEvidence = api.AlertAnomalyEvaluation{}
		} else {
			anomalyEvidence.Reason = api.AlertAnomalyNotificationCooldown
			anomalyEvidence.NextNotificationEligibleAt = &cooldownUntil
		}
	}
	anomalyRecorded := false
	if store, ok := e.store.(state.AlertAnomalyEvaluationStore); isAnomaly && ok {
		accepted, err := store.RecordAlertAnomalyEvaluation(ctx, rule, now, anomalyEvidence)
		if err != nil {
			e.log.Warn("alerts: record anomaly evaluation", "rule", rule.ID, "err", err)
			if recoveryStore != nil {
				return
			}
		} else if !accepted {
			return // Superseded by a rule edit or a newer evaluation.
		} else {
			anomalyRecorded = true
		}
	}
	if anomalyEvidence.Reason == api.AlertAnomalyRecoveryPending {
		return
	}
	stampEvaluated := func() {
		if !anomalyRecorded {
			if err := e.store.SetAlertRuleLastEvaluated(ctx, rule.ID, now); err != nil {
				e.log.Warn("alerts: stamp last_evaluated_at", "rule", rule.ID, "err", err)
			}
		}
	}
	if skipReason != "" {
		switch skipReason {
		case skipDegraded:
			stats.SkippedDegraded++
			if e.ops != nil {
				e.ops.AlertEvalSkippedDegradedTotal()()
			}
			e.log.Warn("alerts: eval skipped degraded source",
				"rule", rule.ID, "metric", string(rule.Metric))
			if !anomalyRecorded {
				if _, err := e.store.SetAlertRuleState(ctx, rule.ID, state.AlertStateDegraded, now); err != nil {
					e.log.Warn("alerts: set state degraded", "rule", rule.ID, "err", err)
				}
			}
		case skipInsufficient, skipPaused:
			stats.SkippedInsufficient++
			if !anomalyRecorded {
				if _, err := e.store.SetAlertRuleState(ctx, rule.ID, state.AlertStateUnknown, now); err != nil {
					e.log.Warn("alerts: set state unknown", "rule", rule.ID, "err", err)
				}
			}
		case skipNoIdentity:
			stats.SkippedNoIdentity++
			e.log.Warn("alerts: eval skipped no identity",
				"rule", rule.ID, "name", rule.Name)
		}
		// Stamp last_evaluated_at so the dashboard's "evaluated N
		// seconds ago" reads true even on a degraded tick. Failures
		// are warn-logged; we never block the next rule.
		stampEvaluated()
		return
	}

	if string(rule.Metric) == api.MetricMCPReadinessUnhealthy {
		e.evalMCPReadinessIncident(ctx, rule, readiness, observed, comparisonResult, now, stats)
		return
	}

	if !comparisonResult {
		if health != nil {
			e.recoverMCPConnectionHealth(ctx, rule, observed, health, now, stats)
		}
		// Healthy tick — comparison false. If an episode was open, flip
		// back to ok and announce the recovery. The episode stays open
		// through degraded and unknown reads, so a firing rule that had
		// one of those before recovering is announced too
		// (ADR-20261104142830).
		if rule.State != state.AlertStateOk {
			held, ok := e.deferredFireRecipients(ctx, rule.ID, rule.LastFiredAt)
			if !ok {
				return
			}
			var changed, wasFiring bool
			var err error
			var notice *state.AlertWebhookStandDown
			confirmed := anomalyEvidence.Reason == api.AlertAnomalyRecoveryConfirmed
			wasFiring = confirmed || e.episodeWasFiring(ctx, rule)
			if isAnomaly {
				var delivery *state.AlertAnomalyRecoveryDelivery
				if wasFiring {
					delivery = &state.AlertAnomalyRecoveryDelivery{Observed: observed, PagerDuty: true}
				}
				changed, notice, err = recoveryStore.ResolveEvaluatedAlertAnomaly(ctx, rule, now, confirmed, delivery)
			} else {
				changed, err = e.store.SetAlertRuleState(ctx, rule.ID, state.AlertStateOk, now)
			}
			if err != nil {
				e.log.Warn("alerts: set state ok", "rule", rule.ID, "err", err)
			} else if changed && wasFiring {
				if e.audit != nil && !api.IsMCPConnectionHealthMetric(string(rule.Metric)) {
					e.audit.Emit(ctx, "alert.resolved", &rule.AccountID, map[string]any{
						"rule_id": rule.ID,
						"rule":    rule.Name,
					})
				}
				// ADR-749: channels hear the recovery so PagerDuty can
				// close the incident the fire opened.
				e.notifyChannels(ctx, rule, alertchannels.EventResolve, observed, now, held.ChannelIDs, nil, isAnomaly)
				if notice != nil {
					if store, ok := e.store.(state.AlertWebhookStandDownStore); ok {
						e.send(ctx, stats, func(stats *Stats) {
							e.sendWebhookStandDown(ctx, ctx, store, *notice, stats)
						})
					}
				} else if !isAnomaly && rule.NotifyResolved && rule.WebhookURL != "" && held.WebhookURL != rule.WebhookURL {
					e.deliverResolve(ctx, rule, &observed, "", now, stats)
				}
			}
		}
		stampEvaluated()
		return
	}

	if health != nil && e.sameMCPHealthIncident(ctx, rule, health) {
		_, _ = e.store.SetAlertRuleState(ctx, rule.ID, state.AlertStateFiring, now)
		_ = e.store.SetAlertRuleLastEvaluated(ctx, rule.ID, now)
		return
	}
	// Comparison fires. Apply the cool-down, then build the dedupe key.
	//
	// The cool-down is a plain time gate on last_fired_at. The dedupe key
	// names "the fire that follows the one at last_fired_at": every
	// evaluator that read the same last_fired_at competes for the same
	// key, the UNIQUE on alert_deliveries.idempotency_key lets exactly
	// one win, and the winner's claim advances last_fired_at so the next
	// fire has a fresh key.
	//
	// The key used to be last_fired_at / cooldown (or now / cooldown on a
	// first fire). last_fired_at only moves when a claim wins, so after
	// the first fire every later tick produced that same key and lost:
	// each rule fired exactly once and then stayed silent — through a
	// sustained breach past its cool-down and for every new incident.
	if !isAnomaly {
		cooldownUntil = e.repeatNotificationCooldownUntil(ctx, rule, now)
	}
	if !cooldownUntil.IsZero() {
		// Still breaching inside the cool-down of the open incident: record
		// the breach even though the cool-down withholds a delivery. That
		// covers a degraded read that recovered, which otherwise read "ok"
		// for a whole incident (production-us hunt #9, H9-94).
		if !isAnomaly && rule.State != state.AlertStateFiring {
			if _, err := e.store.SetAlertRuleState(ctx, rule.ID, state.AlertStateFiring, now); err != nil {
				e.log.Warn("alerts: restore firing state", "rule", rule.ID, "err", err)
			}
		}
		stampEvaluated()
		return
	}
	var previousFire int64
	if !rule.LastFiredAt.IsZero() {
		previousFire = rule.LastFiredAt.UnixNano()
	}
	idempotencyKey := rule.ID + ":after:" + strconv.FormatInt(previousFire, 10)

	// Stamp last_evaluated_at up-front so a successful claim still
	// records "evaluated N seconds ago" if the dispatch path then
	// fails inside RecordAlertDelivery.
	stampEvaluated()

	// Marshal the webhook envelope ONCE so the dedupe row carries
	// the same payload we'll hand to the dispatcher. ClaimAlertFire
	// takes the bytes directly; the same bytes are re-decoded later
	// (webhookout's HTTP body) so we never re-serialise on the
	// dispatch hot path.
	paths := e.investigationPaths(ctx, rule)
	paths.mcpCatalog = catalog
	paths.mcpReadiness = readiness
	paths.mcpHealth = health
	if convergence != nil {
		paths.mcpConvergence = convergence
	}
	extra := baseline.payload(observed)
	if lc, ok := e.readLogContext(ctx, rule, e.appSlug(ctx, rule.AppID), e.now()); ok {
		if extra == nil {
			extra = map[string]any{}
		}
		extra["log_context"] = lc.payload()
	}
	payloadBytes, payloadMap, err := buildPayload(rule, observed, paths, extra)
	if err != nil {
		e.log.Warn("alerts: marshal payload", "rule", rule.ID, "err", err)
		return
	}

	claimCtx := ctx
	if isAnomaly {
		claimCtx = state.WithAlertFireEvaluation(ctx, rule, !channelsOff(ctx), e.now().Add(alertNotificationLease))
	}
	deliveryID, won, recipients, err := e.store.ClaimAlertFire(claimCtx, rule.ID, idempotencyKey, payloadBytes, observed, now)
	if errors.Is(err, state.ErrConflict) {
		return // A rule edit or newer evaluation superseded this fire.
	}
	if err != nil {
		// ErrNotFound is a TOCTOU race (rule deleted between
		// ListEnabledAlertRules and the claim) — log + skip.
		// Other errors are warn-logged + skipped so a transient
		// Postgres blip doesn't kill the tick.
		e.log.Warn("alerts: claim fire", "rule", rule.ID, "err", err)
		return
	}
	if !won {
		// Duplicate inside the cool-down bucket. Silent skip per
		// the contract at state.Store.ClaimAlertFire.
		if !isAnomaly && rule.State == state.AlertStateDegraded {
			if _, err := e.store.SetAlertRuleState(ctx, rule.ID, state.AlertStateFiring, now); err != nil {
				e.log.Warn("alerts: restore firing state", "rule", rule.ID, "err", err)
			}
		}
		return
	}
	stats.Fired++
	if e.ops != nil {
		e.ops.AlertEvalFiredTotal()()
	}

	if recipients.Durable {
		e.dispatchClaimedAlertFire(ctx, rule, recipients, payloadMap, observed, now, stats)
		e.runAction(ctx, rule, deliveryID, observed, now, stats)
		return
	}

	// Use the bindings and handoff decisions from the committed claim.
	held := recipients.Held
	attempted, delivered := e.notifyChannels(ctx, rule, alertchannels.EventFire, observed, now, held.ChannelIDs, recipients.Channels, false)
	if rule.WebhookURL == "" {
		if delivered == 0 && len(held.ChannelIDs) != 0 {
			e.runAction(ctx, rule, deliveryID, observed, now, stats)
			return // The deferred recipients determine the delivery outcome.
		}
		result := webhookout.Result{Attempts: 1, StatusCode: http.StatusOK}
		if delivered == 0 {
			result.StatusCode = 0
			result.Err = fmt.Errorf("no notification channel accepted the alert (%d attempted)", attempted)
		}
		_ = e.recordResult(ctx, rule, deliveryID, observed, result, now, stats)
		e.runAction(ctx, rule, deliveryID, observed, now, stats)
		return
	}
	if held.WebhookURL == rule.WebhookURL {
		e.runAction(ctx, rule, deliveryID, observed, now, stats)
		return
	}
	e.deliverAlert(ctx, rule, deliveryID, observed, payloadMap, now, stats)
}

// repeatNotificationCooldownUntil applies only while the same incident is open.
// A breach after recovery can fire immediately (ADR-20261110090000).
func (e *Evaluator) repeatNotificationCooldownUntil(ctx context.Context, rule state.AlertRule, now time.Time) time.Time {
	cooldown := time.Duration(rule.CooldownMinutes) * time.Minute
	if cooldown <= 0 {
		cooldown = time.Minute // the schema defaults to at least one minute
	}
	until := rule.LastFiredAt.Add(cooldown).UTC()
	if rule.LastFiredAt.IsZero() || !now.Before(until) || !e.episodeWasFiring(ctx, rule) {
		return time.Time{}
	}
	return until
}

func (e *Evaluator) deliverAlert(ctx context.Context, rule state.AlertRule, deliveryID string, observed float64, payload map[string]any, now time.Time, stats *Stats) {
	// The action is once per fire. It runs before the independent webhook
	// transport so an unresponsive receiver cannot hold it up.
	e.runAction(ctx, rule, deliveryID, observed, now, stats)
	e.send(ctx, stats, func(stats *Stats) {
		e.sendAlertWebhook(ctx, ctx, rule, deliveryID, observed, payload, now, stats)
	})
}

func (e *Evaluator) sendAlertWebhook(ctx, sendCtx context.Context, rule state.AlertRule, deliveryID string, observed float64, payloadMap map[string]any, now time.Time, stats *Stats) bool {
	// Unseal the webhook secret. A nil identity or a namespace
	// mismatch is a hard skip — we never dispatch without a valid
	// signature, and we never re-open a future-namespace blob.
	//
	// Prefer the rotation-aware identities slice (issue #316 /
	// ADR-057) over the single identity accessor when both are
	// wired. The fallback to identity preserves the pre-rotation
	// contract for callers that haven't migrated to LoadHostKeys.
	openIdents := e.openIdentities()
	if len(openIdents) == 0 {
		e.log.Warn("alerts: no host age identity; skipping dispatch",
			"rule", rule.ID, "name", rule.Name)
		stats.SkippedNoIdentity++
		return false
	}
	ns, plaintext, err := secretbox.OpenBytesMulti(openIdents, rule.WebhookSecretSealed)
	if err != nil {
		e.log.Warn("alerts: open webhook secret; skipping dispatch",
			"rule", rule.ID, "err", err)
		e.recordFailure(ctx, rule, deliveryID, 0, "secret open failed: "+err.Error())
		return false
	}
	if ns != AlertSecretNamespace && ns != legacyAlertSecretNamespace {
		e.log.Warn("alerts: webhook secret namespace mismatch; skipping dispatch",
			"rule", rule.ID, "got_namespace", ns, "want", AlertSecretNamespace)
		e.recordFailure(ctx, rule, deliveryID, 0, "namespace mismatch: "+ns)
		return false
	}

	// Build the webhook Event. The Dispatcher's header set pins
	// OccurredAt → X-Faas-Alert-Timestamp so the customer's
	// verifier can pin it without parsing the body twice. The
	// delivery.ID is the canonical wire id (X-Faas-Alert-Id) so
	// the customer can dedupe against the alert_deliveries row.
	evt := webhookout.Event{
		ID:         deliveryID,
		OccurredAt: now,
		Rule:       rule.Name,
		RuleName:   rule.Name,
		AppID:      rule.AppID, // "" for account-wide rules; customer keys off Payload.metric + threshold
		Payload:    payloadMap,
	}

	if string(rule.Metric) == api.MetricMCPReadinessUnhealthy {
		if eventID, ok := payloadMap["event_id"].(string); ok {
			evt.ID = eventID
		}
	}

	dctx, cancel := context.WithTimeout(sendCtx, api.AlertWebhookBudget)
	result := e.dispatch.Dispatch(dctx, webhookout.Target{URL: rule.WebhookURL, Signer: e.newSigner(plaintext)}, evt)
	cancel()
	// A timed-out transport still leaves a delivery outcome to persist.
	writeCtx, cancelWrite := context.WithTimeout(ctx, alertDeliveryWriteBudget)
	defer cancelWrite()
	return e.recordResult(writeCtx, rule, deliveryID, observed, result, now, stats) == nil
}

// openIdentities returns the host identities that open webhook secrets,
// preferring the rotation-aware slice (issue #316 / ADR-057) over the single
// identity loader. Empty means none is loaded (FAAS_HOST_AGE_IDENTITY_PATH
// unset): never dispatch without a valid signature.
func (e *Evaluator) openIdentities() []*agekey.Identity {
	var idents []*agekey.Identity
	if e.identities != nil {
		idents = e.identities()
	}
	if len(idents) == 0 && e.identity != nil {
		if single := e.identity(); single != nil {
			idents = []*agekey.Identity{single}
		}
	}
	return idents
}

// deliverResolve sends an opted-in webhook its signed recovery or stand-down.
// A recovery has no delivery-ledger row and runs no rule action.
func (e *Evaluator) deliverResolve(ctx context.Context, rule state.AlertRule, observed *float64, reason string, now time.Time, stats *Stats) {
	e.send(ctx, stats, func(stats *Stats) {
		e.sendResolve(ctx, rule, observed, reason, uuid.NewString(), now, now, stats)
	})
}

func (e *Evaluator) sendResolve(ctx context.Context, rule state.AlertRule, observed *float64, reason, eventID string, resolvedAt, sentAt time.Time, stats *Stats) bool {
	idents := e.openIdentities()
	if len(idents) == 0 {
		stats.SkippedNoIdentity++
		return false
	}
	ns, plaintext, err := secretbox.OpenBytesMulti(idents, rule.WebhookSecretSealed)
	if err != nil || ns != AlertSecretNamespace && ns != legacyAlertSecretNamespace {
		e.log.Warn("alerts: open webhook secret for a resolve; skipping it", "rule", rule.ID, "namespace", ns, "err", err)
		stats.ResolvesFailed++
		return false
	}
	payload := map[string]any{
		"event": eventResolve, "rule_id": rule.ID, "rule_name": rule.Name,
		"metric": string(rule.Metric), "comparison": string(rule.Comparison), "threshold": rule.Threshold,
		"observed": observed, "window": string(rule.WindowSpec), "resolved_at": resolvedAt.UTC().Format(time.RFC3339Nano),
	}
	if reason != "" {
		payload["reason"] = reason
	}
	if rule.EnvironmentScope != "" {
		payload["environment_scope"] = rule.EnvironmentScope
	}
	addEnvironment(payload, rule)
	evt := webhookout.Event{
		ID:         eventID,
		OccurredAt: sentAt,
		Rule:       rule.Name,
		RuleName:   rule.Name,
		AppID:      rule.AppID,
		Payload:    payload,
	}
	dctx, cancel := context.WithTimeout(ctx, api.AlertWebhookBudget)
	defer cancel()
	result := e.dispatch.Dispatch(dctx, webhookout.Target{URL: rule.WebhookURL, Signer: e.newSigner(plaintext)}, evt)
	if result.Err != nil {
		e.log.Warn("alerts: resolve webhook not delivered", "rule", rule.ID, "status", result.StatusCode, "attempts", result.Attempts, "err", result.Err)
		stats.ResolvesFailed++
		return false
	}
	stats.ResolvesDelivered++
	return true
}

// runAction is the SAFE-RELEASES-B fan-out (issue #976 / ADR-122).
// Pulled out of evalRule so the call site stays readable and so
// unit tests can exercise the action path in isolation. The
// function is fail-soft at every branch — log warn + Stats
// increment is the contract. Per CLAUDE.md ownership rules the
// evaluator never writes deployment rows directly; it only
// relays the fire to the ActionExecutor which in turn talks to
// apid via pkg/api.Client (or for the manual-recover path, via
// the existing handlers_rollouts.go surface landed in commit 6).
func (e *Evaluator) runAction(ctx context.Context, rule state.AlertRule, fireID string, observed float64, now time.Time, stats *Stats) {
	action := rule.Action
	// Empty string and the explicit 'webhook' default are the
	// legacy path — ActionExecutor is not consulted.
	if action == "" || action == state.AlertActionWebhook || rule.EnvironmentScope != "" {
		return
	}
	if api.IsEdgeSecurityAlertMetric(string(rule.Metric)) {
		e.log.Warn("alerts: edge security metric cannot execute a deployment action", "rule", rule.ID)
		stats.ActionSkipped++
		return
	}
	// Membership check against the closed vocabulary (mirrors
	// the catalog seed at migrations/00481_alert_rules_action.sql).
	// An unknown action is log-warned + skipped — never silently
	// dropped, never propagated to ActionExecutor.
	if !state.IsValidAlertAction(string(action)) {
		e.log.Warn("alerts: unknown action on rule; skipping in-process fan-out",
			"rule", rule.ID, "name", rule.Name, "action", action)
		stats.ActionSkipped++
		return
	}
	actionExec := e.getActionExec()
	if actionExec == nil {
		// Rollback fires already own an APID outbox entry. Skipping this
		// callback cannot lose that action; other actions still need the
		// in-process executor.
		e.log.Warn("alerts: ActionExecutor not wired; in-process callback skipped",
			"rule", rule.ID, "name", rule.Name, "action", action)
		stats.ActionSkipped++
		return
	}
	if err := ctx.Err(); err != nil {
		// Don't fire a side-effect on a cancelled context — the
		// apid HTTP call would hang or surface an opaque
		// connection-reset.
		return
	}
	var actionErr error
	if claimed, ok := actionExec.(ClaimedActionExecutor); ok {
		actionErr = claimed.ExecuteClaimed(ctx, rule, fireID, observed, now)
	} else {
		actionErr = actionExec.Execute(ctx, rule, observed, now)
	}
	if actionErr != nil {
		// Fail-soft: log warn + bump ActionFailed. The webhook
		// path's result is already stamped on the delivery row;
		// a rollback failure does not block the next tick.
		e.log.Warn("alerts: action execute failed",
			"rule", rule.ID, "name", rule.Name, "action", action, "err", actionErr)
		stats.ActionFailed++
		return
	}
	stats.ActionExecuted++
	if e.ops != nil {
		e.ops.AlertActionExecutedTotal(string(action))()
	}
	if e.audit != nil {
		// Audit kind 'alert.action_executed' is additive; the
		// audit table's kind column is a closed set in E.2 and
		// the seed in migration 00477 already includes it.
		e.audit.Emit(ctx, "alert.action_executed", &rule.AccountID, map[string]any{
			"rule_id":  rule.ID,
			"fire_id":  fireID,
			"rule":     rule.Name,
			"action":   action,
			"observed": observed,
			"fired_at": now.UTC().Format(time.RFC3339Nano),
		})
	}
}

// skip reason codes. Used as sentinels inside evalRule to keep the
// observe() return shape small.
const (
	skipDegraded     = "degraded"
	skipInsufficient = "insufficient"
	skipNoIdentity   = "no_identity"
	skipPaused       = "consumer_paused"
)

// AlertOutcomeDelivered / AlertOutcomeFailed are the closed-vocab
// strings the alert-delivery metric labels use (the wire-side
// AlertDeliveryStatus enum in pkg/state has its own values — see
// state.AlertDeliveryDelivered — which intentionally differ because
// the metric label is a one-axis bucket and the row column is a
// four-state lifecycle). Pinning these as exported constants keeps
// pkg/alerts and pkg/wire/metrics.go in lockstep; goconst catches
// drift if a future rename happens in only one place.
const (
	AlertOutcomeDelivered = "delivered"
	AlertOutcomeFailed    = "failed"
)

// observe returns the metric value for `rule` plus a "fires?"
// comparison result and a skip reason. The two boolean-shaped
// returns are intentionally separate: comparisonResult is the
// threshold verdict, skipReason is a fail-closed "we can't even
// fetch" signal.
func (e *Evaluator) observe(ctx context.Context, rule state.AlertRule) (float64, bool, string) {
	if rule.EnvironmentID != "" {
		return e.observeEnvironment(ctx, rule)
	}
	if string(rule.Metric) == api.MetricMCPReadinessUnhealthy {
		return e.observeMCPReadiness(ctx, rule)
	}
	if api.IsMCPProtocolMetric(string(rule.Metric)) {
		return e.observeMCPProtocol(ctx, rule)
	}
	if api.IsMCPConnectionHealthMetric(string(rule.Metric)) {
		return e.observeMCPConnectionHealth(ctx, rule)
	}
	if api.IsMCPCatalogMonitorMetric(string(rule.Metric)) {
		return e.observeMCPCatalogMonitor(ctx, rule)
	}
	if api.IsMCPPolicyConvergenceMetric(string(rule.Metric)) {
		return e.observeMCPPolicyConvergence(ctx, rule)
	}
	if api.IsEventRetentionAlertMetric(string(rule.Metric)) {
		return e.observeEventRetention(ctx, rule)
	}
	if api.IsEventRecoveryAlertMetric(string(rule.Metric)) {
		return e.observeEventRecovery(ctx, rule)
	}
	if api.IsEventConsumerAlertMetric(string(rule.Metric)) {
		return e.observeEventConsumer(ctx, rule)
	}
	switch rule.Metric {
	case state.AlertMetricWorkflowFailures, state.AlertMetricWorkflowQuotaSkips, state.AlertMetricWorkflowPendingAge, state.AlertMetricWorkflowWaitingAge, state.AlertMetricWorkflowDueAge:
		store, ok := e.store.(state.WorkflowAlertStore)
		if !ok {
			return 0, false, skipDegraded
		}
		now := e.now()
		snapshot, err := store.WorkflowAlertSnapshot(ctx, rule.AccountID, rule.AppID, e.windowStart(rule.WindowSpec, now), now)
		if err != nil {
			e.log.Warn("alerts: read workflow signals", "rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		var value float64
		switch rule.Metric {
		case state.AlertMetricWorkflowFailures:
			value = float64(snapshot.Failures)
		case state.AlertMetricWorkflowQuotaSkips:
			value = float64(snapshot.QuotaSkips)
		case state.AlertMetricWorkflowPendingAge:
			value = snapshot.PendingAgeSeconds
		case state.AlertMetricWorkflowWaitingAge:
			value = snapshot.WaitingAgeSeconds
		case state.AlertMetricWorkflowDueAge:
			value = snapshot.DueAgeSeconds
		}
		return value, compareFloat(value, rule.Comparison, rule.Threshold), ""
	case state.AlertMetricEdgeRuleHits, state.AlertMetricEdgeRuleLogHits, state.AlertMetricEdgeRuleActivity:
		return e.observeEdgeRuleHits(ctx, rule)
	case state.AlertMetricCacheRefreshWakes:
		return e.observeCacheRefreshWakes(ctx, rule)
	case state.AlertMetricRouteInsightsDetected:
		return e.observeRouteInsights(ctx, rule)
	case state.AlertMetricRouteMonitorIncidents, state.AlertMetricRouteHealthHolds:
		return e.observeRouteAlert(ctx, rule)
	case state.AlertMetricAIBudgetAlerts:
		return e.observeAIBudgetAlerts(ctx, rule)
	case state.AlertMetricNegativeMarginCustomers:
		return e.observeNegativeMargins(ctx, rule)
	case state.AlertMetricFailedInvocs:
		if rule.CronID != "" {
			return e.observeCronFailures(ctx, rule)
		}
		// Postgres-backed. No Prometheus dependency; the
		// per-rule source filter expands "any" to every alertable
		// InvocationSource values that ship today.
		since := e.windowStart(rule.WindowSpec, e.now())
		source := rule.FailureSource
		if source == "" || source == state.AlertFailureAny {
			// Empty defaults to "any" per the handler-side
			// schema validation. Sum across the sources below — the table is small
			// (terminal rows only) and the per-rule scan
			// stays bounded.
			return e.summariseFailed(ctx, rule, since)
		}
		n, err := e.countProductionFailures(ctx, rule, state.InvocationSource(source), since)
		if err != nil {
			e.log.Warn("alerts: count failed invocations",
				"rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		return float64(n), compareFloat(float64(n), rule.Comparison, rule.Threshold), ""
	case state.AlertMetricOOMKills:
		return e.observeOOMKills(ctx, rule)
	case state.AlertMetricBootFailures, state.AlertMetricJobFailures:
		return e.observeFailureCount(ctx, rule)
	case state.AlertMetricCronMissedRuns:
		return e.observeCronMissedRuns(ctx, rule)
	case state.AlertMetricAgentRunFailures, state.AlertMetricAgentMissedRuns, state.AlertMetricAgentRunLoops, state.AlertMetricAgentRunSpend, state.AlertMetricAgentRunScore:
		return e.observeAgentAlert(ctx, rule)
	case state.AlertMetricAgentTraceFailures, state.AlertMetricAgentTraceLoops, state.AlertMetricAgentTraceCost, state.AlertMetricAgentTraceScore:
		return e.observeAgentTraceAlert(ctx, rule)
	case state.AlertMetricCacheMemoryUsedPct, state.AlertMetricCacheEvictedKeys, state.AlertMetricCacheResets:
		return e.observeCache(ctx, rule)
	case state.AlertMetricFailedDeployments:
		// Postgres-backed. Issue #1233 / ADR-123.
		// Walks the deployments table per migration 00349.
		since := e.windowStart(rule.WindowSpec, e.now())
		n, err := e.store.CountFailedDeploymentsSince(ctx, rule.AccountID, rule.AppID, since)
		if err != nil {
			e.log.Warn("alerts: count failed deployments",
				"rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		return float64(n), compareFloat(float64(n), rule.Comparison, rule.Threshold), ""
	case state.AlertMetricAPIUp:
		// Postgres-backed binary reachability. Issue #1233 /
		// ADR-123. The rule threshold is the expected count
		// (1 = reachable, 0 = not reachable); comparison 'lt 1'
		// fires when no successful invocation has landed in the
		// window. Cooldown gates redundant fires.
		since := e.windowStart(rule.WindowSpec, e.now())
		ok, err := e.store.WasInvokedSuccessfullySince(ctx, rule.AccountID, rule.AppID, since)
		if err != nil {
			e.log.Warn("alerts: api reachability probe",
				"rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		var observed float64
		if ok {
			observed = 1
		}
		return observed, compareFloat(observed, rule.Comparison, rule.Threshold), ""
	case state.AlertMetricAccountSpendEUR:
		// Postgres-backed MTD SUM. Issue #1233 / ADR-123.
		// Threshold is whole billing-currency units (not cents) per the catalog seed
		// (spend_eur_20 fires at gt 20). CLAUDE.md says "Floats
		// near money fail review" — observed is int64 cents,
		// compareCents rounds the threshold to cents at the
		// seam so the comparison is integer-aligned end-to-end.
		cents, err := e.monthSpendCents(ctx, rule.AccountID)
		if err != nil {
			e.log.Warn("alerts: mtd spend query",
				"rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		return float64(cents) / 100, compareCents(cents, rule.Comparison, rule.Threshold), ""
	case state.AlertMetricCertExpirySeconds:
		// Postgres-backed min-seconds-remaining across the
		// meterd_tenant_surface_cert_expiry_state rows for the
		// (account, app). The walker in cmd/meterd/main.go
		// keeps the table fresh; -1 means "no cert observed
		// yet" and the comparison verdict fires false for
		// any lt threshold (the customer-facing preset uses
		// `lt 1209600` for "fewer than 14 days remaining").
		secs, err := e.store.MinCertExpiryForApp(ctx, rule.AccountID, rule.AppID)
		if err != nil {
			e.log.Warn("alerts: min cert expiry query",
				"rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		if secs < 0 {
			// -1 is the "no certificate observed" sentinel, not a
			// remaining lifetime: compared as a number it is below
			// every "lt" threshold, so the preset fired for every app
			// without a tenant-surface certificate.
			return float64(secs), false, ""
		}
		observed := float64(secs)
		return observed, compareFloat(observed, rule.Comparison, rule.Threshold), ""
	case state.AlertMetricNewErrorFingerprint:
		since := e.windowStart(rule.WindowSpec, e.now())
		n, err := e.store.CountNewErrorFingerprintsSince(ctx, rule.AccountID, rule.AppID, since)
		if err != nil {
			e.log.Warn("alerts: count new error fingerprints",
				"rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		observed := float64(n)
		return observed, compareFloat(observed, rule.Comparison, rule.Threshold), ""
	case state.AlertMetricColdWakeRatePct:
		since := e.windowStart(rule.WindowSpec, e.now())
		observed, err := e.store.ColdWakeRatePctSince(ctx, rule.AccountID, rule.AppID, since)
		if err != nil {
			e.log.Warn("alerts: calculate cold wake rate",
				"rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		return observed, compareFloat(observed, rule.Comparison, rule.Threshold), ""
	case state.AlertMetricDailyCostCents:
		observedCents, err := e.store.DailyCostCents(ctx, rule.AccountID, rule.AppID, e.now())
		if err != nil {
			e.log.Warn("alerts: calculate daily cost",
				"rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		observed := float64(observedCents)
		return observed, compareFloat(observed, rule.Comparison, rule.Threshold), ""
	case state.AlertMetricCertIssuanceFailed:
		// F2: count legacy custom domains that have remained in the failed
		// state beyond the sustained-failure window. This is deliberately a
		// durable state read rather than a PromQL guess so alerting survives
		// a Prometheus restart and shares the same source as the email path.
		cutoff := e.now().Add(-api.CertIssuanceFailedAfter)
		n, err := e.store.CountFailedCertIssuancesSince(ctx, rule.AccountID, rule.AppID, cutoff)
		if err != nil {
			e.log.Warn("alerts: count failed certificate issuances",
				"rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		observed := float64(n)
		return observed, compareFloat(observed, rule.Comparison, rule.Threshold), ""
	case state.AlertMetricMCPTaskPromotionHoldAgeSeconds:
		age, err := e.store.MCPTaskPromotionHoldAgeSeconds(ctx, rule.AccountID, rule.AppID, e.now())
		if err != nil {
			e.log.Warn("alerts: read MCP promotion hold age", "rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		return age, compareFloat(age, rule.Comparison, rule.Threshold), ""
	case state.AlertMetricMCPTasksOldestAgeSeconds:
		// MCP task backlog age is a pushed, current gauge. Never alert on a
		// missing or expired reading: doing so could turn a dead observer into
		// a false healthy zero or fire on a frozen value. The normal alert
		// degraded state makes the missing signal visible to operators.
		metrics, err := e.store.ListCustomMetrics(ctx, rule.AppID)
		if err != nil {
			e.log.Warn("alerts: list MCP task metrics", "rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		now := e.now()
		freshness := time.Duration(api.CustomMetricFreshnessSeconds) * time.Second
		for _, metric := range metrics {
			if metric.Name != string(state.AlertMetricMCPTasksOldestAgeSeconds) {
				continue
			}
			if metric.ObservedAt.IsZero() ||
				now.Sub(metric.ObservedAt) > freshness ||
				metric.Value < 0 || math.IsNaN(metric.Value) || math.IsInf(metric.Value, 0) {
				e.log.Warn("alerts: MCP task age metric is stale or invalid", "rule", rule.ID)
				return 0, false, skipDegraded
			}
			return metric.Value, compareFloat(metric.Value, rule.Comparison, rule.Threshold), ""
		}
		e.log.Warn("alerts: MCP task age metric is missing", "rule", rule.ID)
		return 0, false, skipDegraded
	case state.AlertMetricMCPTasksMetricsStale:
		// This binary health signal intentionally treats missing, stale, and
		// invalid app gauges as an observable breach. Min=0 worker apps also
		// require the dedicated observer heartbeat. It lets operators send a
		// webhook when a publisher disappears, while backend read failures
		// still degrade because the evaluator cannot determine the app signal.
		app, err := e.store.AppByID(ctx, rule.AppID)
		if err != nil {
			e.log.Warn("alerts: get app for MCP task metrics health", "rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		metrics, err := e.store.ListCustomMetrics(ctx, rule.AppID)
		if err != nil {
			e.log.Warn("alerts: list MCP task metrics", "rule", rule.ID, "err", err)
			return 0, false, skipDegraded
		}
		now := e.now()
		freshness := time.Duration(api.CustomMetricFreshnessSeconds) * time.Second
		present := make(map[string]state.CustomMetric, 4)
		for _, metric := range metrics {
			if metric.Name == "mcp_tasks_outstanding" || metric.Name == string(state.AlertMetricMCPTasksOldestAgeSeconds) || metric.Name == "mcp_tasks_without_compatible_worker" || metric.Name == "mcp_tasks_observer_heartbeat" {
				present[metric.Name] = metric
			}
		}
		stale := false
		requiredMetrics := []string{"mcp_tasks_outstanding", string(state.AlertMetricMCPTasksOldestAgeSeconds), "mcp_tasks_without_compatible_worker"}
		if app.Manifest.WorkerReplicas != nil && app.Manifest.WorkerReplicas.Min == 0 {
			requiredMetrics = append(requiredMetrics, "mcp_tasks_observer_heartbeat")
		}
		for _, name := range requiredMetrics {
			metric, ok := present[name]
			if !ok || metric.ObservedAt.IsZero() || now.Sub(metric.ObservedAt) > freshness ||
				metric.Value < 0 || math.IsNaN(metric.Value) || math.IsInf(metric.Value, 0) ||
				(name == "mcp_tasks_observer_heartbeat" && metric.Value != 1) {
				stale = true
				break
			}
		}
		observed := 0.0
		if stale {
			observed = 1
		}
		return observed, compareFloat(observed, rule.Comparison, rule.Threshold), ""
	case state.AlertMetricCustomMetric:
		return e.observeCustomMetric(ctx, rule)
	case state.AlertMetricLogSearchMatches:
		return e.observeLogSearch(ctx, rule)
	case state.AlertMetricSLOBudgetBurn, state.AlertMetricSLOBudgetRemaining:
		return e.observeCustomSLO(ctx, rule)
	case state.AlertMetricSyntheticConsecutiveFailures, state.AlertMetricSyntheticLatencyP95:
		return e.observeSyntheticCheck(ctx, rule)
	case state.AlertMetricSLOBurnRate:
		// PromQL-backed customer SLO signal. FetchSLOBurnRate folds
		// the 1h/14.4x and 6h/6x windows into one effective value so
		// the catalog can keep the normal single-threshold rule shape.
		observed, source := appmetrics.FetchSLOBurnRate(ctx, e.promQL, e.log, rule.AppID)
		if appmetrics.IsDegradedSource(source) {
			return 0, false, skipDegraded
		}
		return observed, compareFloat(observed, rule.Comparison, rule.Threshold), ""
	default:
		// PromQL-driven metrics. Fetch only the series required by this rule;
		// unrelated optional or empty series must not suppress evaluation.
		observed, source := appmetrics.FetchAlertMetric(ctx, e.promQL, e.log, rule.AppID, string(rule.WindowSpec), string(rule.Metric))
		if rule.Metric == state.AlertMetricPreAuthTargetSignalGapPct && appmetrics.IsInsufficientSource(source) {
			return 0, false, skipInsufficient
		}
		if !appmetrics.IsDegradedSource(source) && source != appmetrics.SourcePrometheus {
			// Defensive: any unexpected Source value is treated
			// as degraded so a future appmetrics source type
			// can't silently disable evaluation.
			return 0, false, skipDegraded
		}
		if appmetrics.IsDegradedSource(source) {
			return 0, false, skipDegraded
		}
		breached := compareFloat(observed, rule.Comparison, rule.Threshold)
		if breached && ratioMetric(rule.Metric) {
			// A share or percentile of a handful of requests is not
			// evidence (ADR-20261109153000): one failed wake out of three
			// requests is a 33% error rate.
			requests, src := appmetrics.FetchAlertMetric(ctx, e.promQL, e.log, rule.AppID, string(rule.WindowSpec), "request_count")
			if src != appmetrics.SourcePrometheus {
				return 0, false, skipDegraded
			}
			if requests < api.AlertRatioMinRequests {
				return observed, false, skipInsufficient
			}
		}
		return observed, breached, ""
	}
}

// ratioMetric reports a metric that is a share or a percentile of the
// window's requests, which a minimum request count guards.
func ratioMetric(m state.AlertMetric) bool {
	switch string(m) {
	case "error_rate_pct", "cold_start_pct", "latency_p50_ms", "latency_p95_ms", "latency_p99_ms":
		return true
	}
	return false
}

// observeOOMKills counts the app's OOM kills within the rule window from the
// workload events vmmd records (ADR-121 amendment). The store reads them only
// when it implements state.WorkloadOOMKillLister; one without it degrades the
// rule instead of reporting zero kills.
func (e *Evaluator) observeOOMKills(ctx context.Context, rule state.AlertRule) (float64, bool, string) {
	lister, ok := e.store.(state.WorkloadOOMKillLister)
	if !ok || rule.AppID == "" {
		return 0, false, skipDegraded
	}
	now := e.now()
	rows, err := lister.ListAppWorkloadOOMKills(ctx, sqlc.ListAppWorkloadOOMKillsParams{
		Since:    pgtype.Timestamptz{Time: e.windowStart(rule.WindowSpec, now), Valid: true},
		Until:    pgtype.Timestamptz{Time: now, Valid: true},
		AppID:    rule.AppID,
		RowLimit: 1,
	})
	if err != nil {
		e.log.Warn("alerts: count OOM kills", "rule", rule.ID, "err", err)
		return 0, false, skipDegraded
	}
	n := 0.0
	if len(rows) > 0 {
		n = float64(rows[0].Total)
	}
	return n, compareFloat(n, rule.Comparison, rule.Threshold), ""
}

// observeCache reads a managed cache's usage samples in the rule window
// (ADR-20261116192126 amendment 2). No samples means nobody used the cache,
// which observes zero; a store without samples degrades the rule.
func (e *Evaluator) observeCache(ctx context.Context, rule state.AlertRule) (float64, bool, string) {
	stats, ok := e.store.(state.ManagedValkeyStatsStore)
	if !ok || rule.AppID == "" {
		return 0, false, skipDegraded
	}
	now := e.now()
	window, err := stats.ManagedValkeyCacheWindowStats(ctx, rule.AppID, e.windowStart(rule.WindowSpec, now), now)
	if err != nil {
		e.log.Warn("alerts: read cache samples", "rule", rule.ID, "err", err)
		return 0, false, skipDegraded
	}
	// No samples means no client used the cache in the window: nothing was
	// evicted or reset, but nothing was measured either, so a below-threshold
	// rule must not read that as zero.
	if window.Samples == 0 && (rule.Comparison == state.AlertLt || rule.Comparison == state.AlertLte) {
		return 0, false, skipInsufficient
	}
	var n float64
	switch rule.Metric {
	case state.AlertMetricCacheMemoryUsedPct:
		n = window.MaxUsedPct
	case state.AlertMetricCacheEvictedKeys:
		n = float64(window.EvictedKeys)
	default:
		n = float64(window.Resets)
	}
	return n, compareFloat(n, rule.Comparison, rule.Threshold), ""
}

// observeFailureCount counts the app's failed boots (boot_failures) or the
// account's failed and dead-lettered job runs (job_failures) within the rule
// window. A store without state.FailureAlertCounter, or a boot rule without
// an app, degrades the rule instead of reporting zero failures.
func (e *Evaluator) observeFailureCount(ctx context.Context, rule state.AlertRule) (float64, bool, string) {
	counter, ok := e.store.(state.FailureAlertCounter)
	if !ok {
		return 0, false, skipDegraded
	}
	now := e.now()
	since := e.windowStart(rule.WindowSpec, now)
	var (
		n   int64
		err error
	)
	switch rule.Metric {
	case state.AlertMetricBootFailures:
		if rule.AppID == "" {
			return 0, false, skipDegraded
		}
		n, err = counter.CountAppBootFailures(ctx, rule.AppID, since, now)
	case state.AlertMetricJobFailures:
		if !e.failureFilterTargetLive(ctx, rule) {
			return 0, false, skipDegraded
		}
		n, err = counter.CountAccountFailedJobRuns(ctx, rule.AccountID, rule.JobName, since, now)
	default:
		return 0, false, skipDegraded
	}
	if err != nil {
		e.log.Warn("alerts: count failures", "rule", rule.ID, "metric", rule.Metric, "err", err)
		return 0, false, skipDegraded
	}
	return float64(n), compareFloat(float64(n), rule.Comparison, rule.Threshold), ""
}

// summariseFailed walks every alertable InvocationSource value and sums
// the per-source counts so a rule with source="any" sees the total
// of terminal-failed invocations on (account, app) inside the
// window. Bounded by the closed source set, indexed by account_id +
// state=failed.
func (e *Evaluator) summariseFailed(ctx context.Context, rule state.AlertRule, since time.Time) (float64, bool, string) {
	var total int
	for _, src := range []state.InvocationSource{
		state.InvocationAsyncInvoke,
		state.InvocationQueue,
		state.InvocationDelayedTask,
		state.InvocationCron,
		state.InvocationInboundWebhook,
	} {
		n, err := e.countProductionFailures(ctx, rule, src, since)
		if err != nil {
			e.log.Warn("alerts: count failed invocations (any)",
				"rule", rule.ID, "source", src, "err", err)
			return 0, false, skipDegraded
		}
		total += n
	}
	return float64(total), compareFloat(float64(total), rule.Comparison, rule.Threshold), ""
}

// windowStart translates a closed AlertWindowSpec to a time.Time.
// Tests inject a fixed clock; production uses e.now().
func (e *Evaluator) windowStart(spec state.AlertWindowSpec, now time.Time) time.Time {
	var d time.Duration
	switch spec {
	case state.AlertWindow5m:
		d = 5 * time.Minute
	case state.AlertWindow15m:
		d = 15 * time.Minute
	case state.AlertWindow1h:
		d = time.Hour
	case state.AlertWindow6h:
		d = 6 * time.Hour
	case state.AlertWindow24h:
		d = 24 * time.Hour
	case state.AlertWindow7d:
		d = 7 * 24 * time.Hour
	case state.AlertWindow15d:
		d = 15 * 24 * time.Hour
	default:
		// Default to 5m (matches appmetrics.DefaultRange).
		d = 5 * time.Minute
	}
	return now.Add(-d)
}

// compareFloat applies the closed-vocabulary comparison. Returns
// true if the comparison fires (e.g. observed gt threshold).
func compareFloat(observed float64, op state.AlertComparison, threshold float64) bool {
	switch op {
	case state.AlertGt:
		return observed > threshold
	case state.AlertGte:
		return observed >= threshold
	case state.AlertLt:
		return observed < threshold
	case state.AlertLte:
		return observed <= threshold
	default:
		// Unknown operator is fail-safe (no fire). The closed
		// vocabulary at state.AlertComparison rejects unknown
		// values at creation, but a defensive default keeps a
		// future operator safe.
		return false
	}
}

// compareCents is the integer-aligned sibling of compareFloat for
// monetary metrics (issue #1233 / ADR-123, account_spend_eur).
// CLAUDE.md mandates "Floats near money fail review" — the
// AccountSpend path stores cents (int64) and the catalog's
// spend_eur_20 preset ships a threshold in whole billing-currency units (20.0), so we convert
// thresholdEUR to cents ONCE at the seam (rounded half-to-even
// avoids the 19.995 phantom-fire at the month edge) and
// compare two integers. No further float math touches the value.
func compareCents(observedCents int64, op state.AlertComparison, thresholdEUR float64) bool {
	// math.Round(threshold*100)/100 then *100 keeps the float out
	// of the comparison — banker's rounding via math.RoundToEven.
	thresholdCents := int64(math.RoundToEven(thresholdEUR * 100))
	switch op {
	case state.AlertGt:
		return observedCents > thresholdCents
	case state.AlertGte:
		return observedCents >= thresholdCents
	case state.AlertLt:
		return observedCents < thresholdCents
	case state.AlertLte:
		return observedCents <= thresholdCents
	default:
		return false
	}
}

// buildPayload serialises the JSON envelope recorded on
// alert_deliveries.payload and sent to the customer webhook. Same
// shape for the dashboard scrape + the wire — saves a second
// marshal on the dispatch hot path.
//
// Returns ([]byte, map, error). The bytes are what ClaimAlertFire
// stores on alert_deliveries.payload (JSONB column); the map is
// what webhookout.Dispatcher encodes into the HTTP body. By sharing
// the canonical map across both sides, we guarantee the dashboard
// scrape and the customer's webhook see the same envelope — one
// source of truth, one marshal per firing.
type investigationPaths struct {
	mcpReadiness     []api.MCPReadinessMonitorStatus
	mcpHealth        *api.MCPConnectionHealthSnapshot
	mcpCatalog       *api.MCPCatalogMonitorSignal
	mcpConvergence   *api.MCPPolicyConvergenceSnapshot
	observations     string
	dashboard        string
	cacheRulePath    string
	appID            string
	workflowRuns     string
	workflowDeadRuns string
	storedWorkflows  string
}

func (e *Evaluator) investigationPaths(ctx context.Context, rule state.AlertRule) investigationPaths {
	workflow := isWorkflowMetric(rule.Metric)
	cacheWakes := rule.Metric == state.AlertMetricCacheRefreshWakes
	if (!workflow && !cacheWakes && !preAuthObservationMetric(rule.Metric)) || rule.AppID == "" {
		return investigationPaths{}
	}
	ctx, cancel := context.WithTimeout(ctx, api.WorkflowAlertSnapshotReadTimeout)
	defer cancel()
	app, err := e.store.AppByID(ctx, rule.AppID)
	if err != nil || app.AccountID != rule.AccountID || app.Slug == "" {
		e.log.Warn("alerts: cannot resolve app for investigation links", "rule", rule.ID, "error", err)
		return investigationPaths{}
	}
	slug, rng := url.PathEscape(app.Slug), url.QueryEscape(string(rule.WindowSpec))
	if cacheWakes {
		paths := investigationPaths{dashboard: cacheWakeSettingsPath(app.Slug, rule.EdgeRuleID)}
		if edge, err := e.cacheRuleForAlert(ctx, rule); err == nil {
			paths.cacheRulePath = edge.MatchPath
		}
		return paths
	}
	if workflow {
		paths := investigationPaths{appID: app.ID, storedWorkflows: "/v1/apps/" + slug + "/workflows/stored"}
		paths.workflowRuns = "/v1/apps/" + slug + "/workflows/runs"
		if rule.Metric == state.AlertMetricWorkflowFailures {
			paths.workflowDeadRuns = paths.workflowRuns + "?status=dead"
			paths.workflowRuns += "?status=failed"
		}
		return paths
	}
	return investigationPaths{
		observations: "/v1/apps/" + slug + "/pre-auth-observations?range=" + rng,
		dashboard:    "/dashboard/apps/" + slug + "/pre-auth?range=" + rng,
	}
}

// preAuthObservationMetric reports metrics whose alert payload links to the
// app's pre-auth observations and dashboard view.
func preAuthObservationMetric(metric state.AlertMetric) bool {
	switch metric {
	case state.AlertMetricPreAuthTargetThreshold, state.AlertMetricPreAuthTargetSignalGapPct, state.AlertMetricPreAuthPressure:
		return true
	}
	return false
}

// The webhook payload's event names, shared with the MCP connection-health
// payloads: every fire says alert.fired, and a rule with notify_resolved also
// sends alert.resolved when it recovers (ADR-20261029203000).
const (
	eventFire    = "alert.fired"
	eventResolve = "alert.resolved"
)

func buildPayload(rule state.AlertRule, observed float64, paths investigationPaths, extra map[string]any) ([]byte, map[string]any, error) {
	m := map[string]any{
		"event":      eventFire,
		"rule_id":    rule.ID,
		"rule_name":  rule.Name,
		"metric":     string(rule.Metric),
		"comparison": string(rule.Comparison),
		"threshold":  rule.Threshold,
		"observed":   observed,
		"window":     string(rule.WindowSpec),
		"fired_at":   time.Now().UTC().Format(time.RFC3339Nano),
	}
	if rule.EnvironmentScope != "" {
		m["environment_scope"] = rule.EnvironmentScope
	}
	if api.IsMCPProtocolMetric(string(rule.Metric)) {
		m["app_id"] = rule.AppID
		m["mcp_protocol"] = map[string]any{"min_calls": rule.MCPMinCalls, "for_minutes": rule.MCPForMinutes, "source": "starter_reported", "sample_interval_seconds": 30}
	}
	addEnvironment(m, rule)
	if rule.EventSubscriptionID != "" {
		m["event_subscription_id"] = rule.EventSubscriptionID
	}
	if rule.FailureSource != "" {
		m["failure_source"] = string(rule.FailureSource)
	}
	if rule.CustomMetricName != "" {
		m["custom_metric_name"] = rule.CustomMetricName
		if len(rule.CustomMetricLabels) > 0 {
			m["custom_metric_labels"] = rule.CustomMetricLabels
		}
	}
	if rule.LogQuery != "" {
		m["log_query"] = rule.LogQuery
	}
	if rule.SLOID != "" {
		m["slo_id"] = rule.SLOID
	}
	if rule.SyntheticCheckID != "" {
		m["synthetic_check_id"] = rule.SyntheticCheckID
	}
	if rule.EdgeRuleID != "" {
		m["edge_rule_id"] = rule.EdgeRuleID
	}
	if paths.observations != "" {
		m["observations_path"] = paths.observations
	}
	if paths.dashboard != "" {
		m["dashboard_path"] = paths.dashboard
	}
	if paths.cacheRulePath != "" {
		m["cache_rule_path"] = paths.cacheRulePath
	}
	if paths.workflowRuns != "" {
		m["app_id"] = paths.appID
		m["workflow_runs_path"] = paths.workflowRuns
		m["stored_workflows_path"] = paths.storedWorkflows
		if paths.workflowDeadRuns != "" {
			m["workflow_dead_runs_path"] = paths.workflowDeadRuns
		}
	}
	for k, v := range extra { // ADR-744 baseline fields
		m[k] = v
	}
	if paths.mcpHealth != nil {
		m["mcp_connection_health"] = paths.mcpHealth
		m["incident_id"] = paths.mcpHealth.Fingerprints[api.MCPConnectionHealthKind(string(rule.Metric))]
		m["event"] = "alert.fired"
	}
	if string(rule.Metric) == api.MetricMCPReadinessUnhealthy {
		m["app_id"] = rule.AppID
	}
	if rule.MCPReadinessScope != "" {
		m["mcp_readiness_scope"] = rule.MCPReadinessScope
	}
	if paths.mcpReadiness != nil {
		m["mcp_readiness_coverage_fingerprint"] = readinessCoverageFingerprint(paths.mcpReadiness)
		m["mcp_readiness_scopes"] = readinessEventScopes(paths.mcpReadiness)
		monitors := append([]api.MCPReadinessMonitorStatus{}, paths.mcpReadiness...)
		if len(monitors) > 50 {
			monitors = monitors[:50]
		}
		for i := range monitors {
			monitors[i].History = nil
		}
		m["mcp_readiness"] = monitors
	}
	if paths.mcpCatalog != nil {
		m["mcp_catalog"] = paths.mcpCatalog
	}
	if paths.mcpConvergence != nil {
		m["mcp_convergence"] = paths.mcpConvergence
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, nil, fmt.Errorf("alerts: marshal payload: %w", err)
	}
	return b, m, nil
}

// recordResult closes the loop: UpdateAlertDeliveryStatus stamps the
// final status + attempt count + last error onto the dedupe row
// already inserted by ClaimAlertFire + RecordAlertDelivery. On a
// deliveryFailureText explains a failed delivery. A receiver that kept
// answering an error status until the delivery budget ran out read
// "http 500: context deadline exceeded", as if the receiver had timed out
// (ADR-20261110090000).
func deliveryFailureText(result webhookout.Result) string {
	switch {
	case result.Err != nil && errors.Is(result.Err, context.DeadlineExceeded) && result.StatusCode > 0:
		return fmt.Sprintf("receiver answered HTTP %d; retries stopped when the %s delivery budget ran out", result.StatusCode, api.AlertWebhookBudget)
	case result.Err != nil && errors.Is(result.Err, context.DeadlineExceeded):
		return fmt.Sprintf("receiver did not answer within the %s delivery budget", api.AlertWebhookBudget)
	case result.Err != nil:
		return result.Err.Error()
	case result.StatusCode > 0:
		return fmt.Sprintf("receiver answered HTTP %d", result.StatusCode)
	}
	return "unknown dispatch failure"
}

// successful delivery the alert.delivered audit is emitted; on a
// failure, alert.failed.
func (e *Evaluator) recordResult(ctx context.Context, rule state.AlertRule, deliveryID string, observed float64, result webhookout.Result, now time.Time, stats *Stats) error {
	status := state.AlertDeliveryFailed
	lastErr := ""
	deliveredAt := (*time.Time)(nil)
	if result.Err == nil && result.StatusCode >= 200 && result.StatusCode < 400 {
		status = state.AlertDeliveryDelivered
		stats.Delivered++
		if e.ops != nil {
			e.ops.AlertDeliveryAttemptsTotal(AlertOutcomeDelivered)()
		}
		// When the receiver accepted it, not when the rule fired: the two
		// differ by the delivery's retries (ADR-20261110090000).
		at := e.now()
		deliveredAt = &at
	} else {
		stats.Failed++
		if e.ops != nil {
			e.ops.AlertDeliveryAttemptsTotal(AlertOutcomeFailed)()
		}
		lastErr = deliveryFailureText(result)
	}

	if err := e.store.UpdateAlertDeliveryStatus(ctx, deliveryID, status, result.Attempts, result.StatusCode, lastErr, deliveredAt); err != nil {
		e.log.Warn("alerts: update delivery status",
			"rule", rule.ID, "delivery_id", deliveryID, "err", err)
		return err
	}

	e.auditDeliveryResult(ctx, rule, deliveryID, observed, result, status)
	return nil
}

func (e *Evaluator) auditDeliveryResult(ctx context.Context, rule state.AlertRule, deliveryID string, observed float64, result webhookout.Result, status state.AlertDeliveryStatus) {
	if e.audit != nil {
		kind := "alert.delivered"
		if status != state.AlertDeliveryDelivered {
			kind = "alert.failed"
		}
		e.audit.Emit(ctx, kind, &rule.AccountID, map[string]any{
			"rule_id":     rule.ID,
			"rule":        rule.Name,
			"delivery_id": deliveryID,
			"attempts":    result.Attempts,
			"status_code": result.StatusCode,
			"observed":    observed,
		})
	}
}

// recordFailure records a non-dispatch failure (secret open, namespace
// mismatch) on the delivery row already inserted by
// RecordAlertDelivery. Used when we never even reached the dispatcher.
func (e *Evaluator) recordFailure(ctx context.Context, rule state.AlertRule, deliveryID string, statusCode int, lastErr string) {
	if err := e.store.UpdateAlertDeliveryStatus(ctx, deliveryID, state.AlertDeliveryFailed, 0, statusCode, lastErr, nil); err != nil {
		e.log.Warn("alerts: update delivery status (pre-dispatch failure)",
			"rule", rule.ID, "delivery_id", deliveryID, "err", err)
	}
	if e.audit != nil {
		e.audit.Emit(ctx, "alert.failed", &rule.AccountID, map[string]any{
			"rule_id":     rule.ID,
			"rule":        rule.Name,
			"delivery_id": deliveryID,
			"last_error":  lastErr,
		})
	}
}
