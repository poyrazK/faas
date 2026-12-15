package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/audit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/dispatch"
	"github.com/onebox-faas/faas/pkg/exclusivework"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/trafficrevocation"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// Compile-time guarantee the unified invocations drain depends on
// the pkg/dispatch contract (ADR-134 §6.7). The drain consumes
// RetryPolicy, DeadlinePolicy, and dispatch.Job once per-row
// fields land on the invocations table in PR-B; today only the
// type dependency is wired so a future API change to pkg/dispatch
// surfaces in this file's compile, not at runtime.
var _ dispatch.JobKind = dispatch.JobKindInvocation

// ErrPermanentInvoke is the sentinel the gateway returns when an
// envelope is permanently undeliverable (4xx — bad payload, app
// deleted, no such method). The drain maps this to state='failed'
// (retryAfter=0) instead of bouncing the row back to pending; a
// retried bad payload just keeps failing.
var ErrPermanentInvoke = errors.New("sched: permanent invoke error")

// applicationStatusError is a failure the app's own code returned: a 4xx,
// or a 500 the runner marked handler_error. It wraps ErrPermanentInvoke and
// keeps the status, so an event delivery can tell a handler that threw from
// one that refused its input (ADR-20261031100001).
type applicationStatusError struct {
	status int
	err    error
}

func (e applicationStatusError) Error() string { return e.err.Error() }
func (e applicationStatusError) Unwrap() error { return e.err }

// Is makes an application status failure count as ErrAppAnswered.
func (e applicationStatusError) Is(target error) bool { return target == ErrAppAnswered }

// ErrDispatchRefused marks a 5xx answer from gatewayd-internal's dispatch
// endpoint. The endpoint answers 200 with the app's response whenever the
// app received the request, so a 5xx means the gateway refused or failed
// the dispatch before the app saw it.
var ErrDispatchRefused = errors.New("sched: gateway refused the dispatch")

// dispatchRefusedError keeps the gateway's own message as the error text
// while matching ErrDispatchRefused.
type dispatchRefusedError struct{ err error }

func (e dispatchRefusedError) Error() string        { return e.err.Error() }
func (e dispatchRefusedError) Unwrap() error        { return e.err }
func (e dispatchRefusedError) Is(target error) bool { return target == ErrDispatchRefused }

// ErrAppAnswered marks a delivery that failed on the app's own answer: an
// error status or a runner exception inside the gateway's 200 envelope. The
// cron delivery metric counts it as app_error, not as a platform failure.
var ErrAppAnswered = errors.New("sched: the app answered with an error")

// appAnsweredError marks an app answer that is not an applicationStatusError
// (an ordinary 5xx), keeping its message while matching ErrAppAnswered.
type appAnsweredError struct{ err error }

func (e appAnsweredError) Error() string        { return e.err.Error() }
func (e appAnsweredError) Unwrap() error        { return e.err }
func (e appAnsweredError) Is(target error) bool { return target == ErrAppAnswered }

// ErrPermanentWake is the sentinel for wake errors that the drain
// will never recover from (no such app, app PARKED, account deleted).
// Surfaced by the engine's Wake implementation; the drain short-circuits
// to state='failed'.
var ErrPermanentWake = errors.New("sched: permanent wake error")

// ErrDispatchTimeout is the sentinel a wake or invoke path wraps when
// the failure was a blown deadline rather than a rejection — a gateway
// 504, an expired claim lease, or a context deadline. It exists purely
// so the durable outcome (issue #791, migrations/00166) can say
// "timeout" instead of the undifferentiated "failed", which is what
// makes the per-cron run history able to render a distinct timeout
// row. It says nothing about retryability: a timeout may be transient
// or permanent, and that decision stays with ErrPermanentWake /
// ErrPermanentInvoke.
var ErrDispatchTimeout = errors.New("sched: dispatch timeout")

// failOutcome classifies a dispatch error for the durable outcome
// column. Deliberately sentinel-based (errors.Is) rather than
// string-matching the error text: last_error is operator-facing and
// unversioned, and the two producers already vary their prefixes
// ("wake: " / "invoke: ").
//
// context.DeadlineExceeded is folded in because both the engine's
// Wake and the gateway's Invoke surface a blown context that way
// without necessarily wrapping our own sentinel.
func failOutcome(err error) state.FailOption {
	if errors.Is(err, ErrDispatchTimeout) || errors.Is(err, context.DeadlineExceeded) {
		return state.WithOutcome(state.OutcomeTimeout)
	}
	return state.WithOutcome(state.OutcomeFailed)
}

// Drain is the Move 1 event-shaped scheduler. It walks due rows from
// the unified invocations table (async_invoke / queue / delayed_task /
// cron) and dispatches them through the wake gate. Cron rows arrive
// via the cron loop's EnqueueInvocation call; the drain itself only
// owns the state-machine transitions pending → dispatching →
// completed/failed.
//
// Architecture notes (matching the §14 ownership table):
//
//   - schedd is the single writer to instances (CLAUDE.md); the drain
//     reuses engine.Wake so the same wake gate / admit path that
//     customer traffic uses applies (this is the entire point of
//     "event-shaped traffic reaches the same wake gate as HTTP
//     traffic" — no second admission policy).
//   - The drain is fan-in for four `source` values; they share one
//     hot index (invocations_due_idx on due_at WHERE state='pending')
//     and one drain tick (1s safety + pg_notify invocation_due).
//   - Always-Wake (idempotent): every dispatch calls engine.Wake
//     even if an instance is already RUNNING. Today this costs a
//     round-trip to schedd's Wake RPC; if profiling shows it on a
//     hot path Move 2 can short-circuit using ListAppsForWake +
//     RunningInstanceForApp. For Move 1 we pay the round-trip for
//     correctness.
//   - Delayed-task caps are admission-only. Once apid has durably accepted a
//     task, the drain dispatches it even if the account later changes plans.
//   - No new daemon: drains live inside cmd/schedd. The schedd main
//     goroutine subscribes to invocation_due + runDrainTick (1s).
type Drain struct {
	store    state.Store
	engine   *Engine
	gateway  GatewaySynth
	notifier Notifier
	log      *slog.Logger
	now      func() time.Time
	// financialAdmission is state.CheckFinancialBudgetAdmissionForScope; a
	// test holds an app through it without a funded compute ledger.
	financialAdmission func(context.Context, state.Store, state.App, string, string, time.Time) error
	batchSize          int
	audit              *audit.Auditor
	ops                *wire.OpsMetrics
	appTasks           *AppTaskCoordinator
	// wakeLeaseSeconds is the lease a claimed invocation holds. The
	// drain races claim → wake → invoke → complete inside this window.
	// 60s is generous (the Wake+Invoke flow normally completes in well
	// under 1s when the instance is RUNNING), but padding survives
	// slow SnapRestore cold boots on Scale plans.
	wakeLeaseSeconds int
	// retryAfterSeconds is what transient errors push due_at forward
	// by. 5s is short enough that user-visible delay doesn't drift
	// far past the SLO; long enough that the drain doesn't fan out a
	// hot loop on a stuck backend.
	retryAfterSeconds int
	// dispatchConcurrency bounds the number of non-queue invocations
	// dispatched in parallel for one drain tick. Queue-source rows stay
	// serial per app so the FIFO contract is preserved.
	dispatchConcurrency int
	// longSlots bounds the invocations of long-timeout apps (ADR-1180)
	// this drain delivers in the background. A long invocation must not
	// hold the tick, and with it every other tenant's due work.
	longSlots chan struct{}
	// longQueueApps holds the apps whose FIFO queue message is being
	// delivered in the background; their next message waits for it.
	longMu        sync.Mutex
	longQueueApps map[string]bool
	// slots is the inline dispatch pool every tick shares
	// (ADR-20261027160930), sized from dispatchConcurrency on first use;
	// inline tracks the dispatches it runs.
	slotsOnce sync.Once
	slots     *drainSlots
	inline    sync.WaitGroup
	// round is where the walk of the due backlog resumes on the next tick
	// (ADR-20261101091437).
	round dueRound
	// accts caches Active(account_id) lookups for the suspended-skip
	// check (Move 2). One entry per account; the 5s TTL collapses the
	// 64-row batch's per-row AccountByID into ≤0.2 RPS at Meta's
	// "everyone suspends at once" worst case.
	accts              *acctCache
	trafficRevocations *trafficrevocation.Registry
	// tickInterval is Run's safety tick; leaseRecoveryInterval spaces the
	// lease recovery sweeps (DefaultDrainLeaseRecoveryInterval).
	tickInterval          time.Duration
	leaseRecoveryInterval time.Duration
}

// DefaultDrainLeaseRecoveryInterval spaces the drain's lease recovery: the
// event acknowledgment expiry (with its retention prunes) and the requeue of
// rows whose dispatch lease expired. Those leases run 30 s and longer, so a
// few seconds' delay changes nothing visible. Run used to recover on every
// tick and on every invocation_due notification: about a dozen statements a
// second per schedd while idle, and a dozen more per enqueued invocation.
const DefaultDrainLeaseRecoveryInterval = 5 * time.Second

// DefaultDrainDispatchConcurrency is deliberately small: it removes the
// serial scheduler bottleneck without allowing one noisy account to consume
// the entire schedd process. Operators can tune it with
// FAAS_SCHEDD_INVOCATION_DISPATCH_CONCURRENCY.
const DefaultDrainDispatchConcurrency = 8

// DefaultDrainLongDispatches bounds the invocations of long-timeout apps
// (ADR-1180) one drain delivers in the background at once. A row beyond it
// stays pending for a later tick.
const DefaultDrainLongDispatches = 256

// expiredInvocationReclaimer is implemented by the durable stores. Keeping
// this as a narrow optional interface preserves the broad state.Store test
// seam while making lease recovery part of the production drain contract.
type expiredInvocationReclaimer interface {
	RequeueExpiredInvocations(context.Context, time.Time, int) (int, error)
}

// acctCache is a tiny TTL map. Move 2 hardware-plan: the suspended-account
// check needs to avoid 64 AccountByID round-trips per batch under steady
// load. Five seconds is the natural window — same order as the per-app
// plan cache (cmd/apid uses a 5 s memo) and short enough that a
// reactivation lands within a SLO.
type acctCache struct {
	mu  sync.Mutex
	now func() time.Time
	m   map[string]acctCacheEntry
}

type acctCacheEntry struct {
	active    bool
	expiresAt time.Time
}

func newAcctCache(now func() time.Time) *acctCache {
	return &acctCache{now: now, m: map[string]acctCacheEntry{}}
}

func (c *acctCache) get(accountID string) (acctCacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[accountID]
	if !ok || !c.now().Before(e.expiresAt) {
		return acctCacheEntry{}, false
	}
	return e, true
}

func (c *acctCache) put(accountID string, active bool, expiresAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[accountID] = acctCacheEntry{active: active, expiresAt: expiresAt}
}

// DrainOption configures the Drain without leaking every field to the
// caller; cmd/schedd only sets the ones the production code cares about.
type DrainOption func(*Drain)

func WithDrainBatchSize(n int) DrainOption  { return func(d *Drain) { d.batchSize = n } }
func WithDrainWakeLease(s int) DrainOption  { return func(d *Drain) { d.wakeLeaseSeconds = s } }
func WithDrainRetryAfter(s int) DrainOption { return func(d *Drain) { d.retryAfterSeconds = s } }
func WithDrainDispatchConcurrency(n int) DrainOption {
	return func(d *Drain) { d.dispatchConcurrency = n }
}
func WithDrainNow(now func() time.Time) DrainOption { return func(d *Drain) { d.now = now } }

// WithDrainCadence sets Run's safety tick and lease recovery spacing; a
// non-positive value keeps the default.
func WithDrainCadence(tick, leaseRecovery time.Duration) DrainOption {
	return func(d *Drain) {
		if tick > 0 {
			d.tickInterval = tick
		}
		if leaseRecovery > 0 {
			d.leaseRecoveryInterval = leaseRecovery
		}
	}
}
func WithDrainLogger(l *slog.Logger) DrainOption       { return func(d *Drain) { d.log = l } }
func WithDrainGatewaySynth(g GatewaySynth) DrainOption { return func(d *Drain) { d.gateway = g } }
func WithDrainNotifier(n Notifier) DrainOption         { return func(d *Drain) { d.notifier = n } }
func WithDrainAudit(a *audit.Auditor) DrainOption      { return func(d *Drain) { d.audit = a } }
func WithDrainOpsMetrics(m *wire.OpsMetrics) DrainOption {
	return func(d *Drain) { d.ops = m }
}
func WithDrainAppTaskCoordinator(c *AppTaskCoordinator) DrainOption {
	return func(d *Drain) { d.appTasks = c }
}

// NewDrain wires the dependencies. Defaults are conservative: 64-batch
// per tick, 60s wake lease, 5s retry-after, real clock.
func NewDrain(store state.Store, engine *Engine, opts ...DrainOption) *Drain {
	d := &Drain{
		store:                 store,
		engine:                engine,
		now:                   time.Now,
		batchSize:             64,
		wakeLeaseSeconds:      60,
		retryAfterSeconds:     5,
		dispatchConcurrency:   DefaultDrainDispatchConcurrency,
		longSlots:             make(chan struct{}, DefaultDrainLongDispatches),
		longQueueApps:         map[string]bool{},
		log:                   slog.Default(),
		financialAdmission:    state.CheckFinancialBudgetAdmissionForScope,
		tickInterval:          time.Second,
		leaseRecoveryInterval: DefaultDrainLeaseRecoveryInterval,
	}
	for _, o := range opts {
		o(d)
	}
	// acctCache is wired last so it adopts the Drain's now() injection
	// (tests use WithDrainNow to exercise TTL boundaries). Move 2.
	d.accts = newAcctCache(d.now)
	return d
}

// emitDeadLetter records the cross-daemon DLQ routing contract after the
// source invocation has been durably moved to dead_letter. The store trigger
// owns the ledger projection; this helper owns only best-effort observability.
func (d *Drain) emitDeadLetter(ctx context.Context, inv state.Invocation, reason string) {
	if d == nil {
		return
	}
	if d.ops != nil {
		d.ops.ObserveDLQEvent(inv.AppID, reason)
	}
	if d.audit != nil {
		accountID := inv.AccountID
		var subject *string
		if accountID != "" {
			subject = &accountID
		}
		d.audit.Emit(ctx, "app.dlq.event_routed", subject, map[string]any{
			"app_id": inv.AppID, "source_id": inv.ID, "source": "invocation",
			"origin": string(inv.Source), "error_kind": reason,
		})
	}
}

// Run blocks until ctx is cancelled. It listens on notif for
// invocation_due events (the drain's hot wake) and a 1s safety ticker
// (in case a notify is dropped or the LISTEN connection hiccups — pg_notify
// is fire-and-forget over a single LISTEN session).
//
// Both paths call tickDue, which drains the due queue in 64-row batches
// until either the slice is shorter than the batch or no rows remain. The
// notifications already queued behind the one handled are dropped first:
// every enqueued invocation sends one, and a single walk lists them all.
// Lease recovery runs on the safety tick, at most every
// leaseRecoveryInterval.
func (d *Drain) Run(ctx context.Context, notif <-chan db.Notification) error {
	ticker := time.NewTicker(d.tickInterval)
	defer ticker.Stop()
	recovery := drainLeaseRecovery{every: d.leaseRecoveryInterval}
	for {
		select {
		case <-ctx.Done():
			return nil
		case n, ok := <-notif:
			if !ok {
				// Channel closed: pg_notify connection dropped. The
				// reconnect wrapper in cmd/schedd re-opens the
				// channel; here we just continue on tick + the
				// reconnected channel's first emission.
				continue
			}
			if n.Channel != db.NotifyInvocationDue {
				continue
			}
			coalesceInvocationDue(notif)
			d.tickDue(ctx)
		case now := <-ticker.C:
			if recovery.due(now) {
				d.Tick(ctx)
			} else {
				d.tickDue(ctx)
			}
		}
	}
}

// drainLeaseRecovery spaces Run's lease recovery sweeps.
type drainLeaseRecovery struct {
	every time.Duration
	last  time.Time
}

// due reports whether a recovery sweep should run at now, and if so records
// it. The first call is always due.
func (r *drainLeaseRecovery) due(now time.Time) bool {
	if !r.last.IsZero() && now.Sub(r.last) < r.every {
		return false
	}
	r.last = now
	return true
}

// coalesceInvocationDue drops the notifications already queued on notif.
func coalesceInvocationDue(notif <-chan db.Notification) {
	for {
		select {
		case _, ok := <-notif:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

// Tick is one full drain cycle: start-deadline expiry, lease recovery, then
// the due walk. Public so tests can drive it without spinning Run().
func (d *Drain) Tick(ctx context.Context) {
	d.expireDue(ctx)
	d.recoverExpiredLeases(ctx)
	d.walkDue(ctx)
}

// tickDue is Tick without lease recovery: what an invocation_due
// notification, or a safety tick between recoveries, needs.
func (d *Drain) tickDue(ctx context.Context) {
	d.expireDue(ctx)
	d.walkDue(ctx)
}

// expireDue retires work past its start deadline and dispatches due
// exclusive operations. It runs before every walk: claiming does not
// re-check these deadlines.
func (d *Drain) expireDue(ctx context.Context) {
	if expirer, ok := d.store.(state.ScheduledInvocationDeadlineStore); ok {
		if count, err := expirer.ExpireUnstartedScheduledCronInvocations(ctx, d.now(), d.batchSize); err != nil {
			d.log.Warn("drain: expire scheduled cron invocations", "err", err)
		} else if count > 0 {
			d.log.Info("drain: expired scheduled cron invocations past start deadline", "count", count)
		}
	}
	d.tickExclusiveOperations(ctx)
	if expirer, ok := d.store.(interface {
		ExpirePendingKeyedInvocations(context.Context, time.Time, int) (int, error)
	}); ok {
		if _, err := expirer.ExpirePendingKeyedInvocations(ctx, d.now(), d.batchSize); err != nil {
			d.log.Warn("drain: expire pending keyed work", "err", err)
		}
	}
}

// recoverExpiredLeases expires event acknowledgments past their lease and
// requeues rows whose dispatch lease ran out.
func (d *Drain) recoverExpiredLeases(ctx context.Context) {
	// A crashed schedd/gateway can leave a row in dispatching after its
	// wake/invoke lease expires. Requeue those rows before reading pending
	// work so the next scheduler tick can make progress. The store update is
	// conditional on the expired lease and bounded to the same batch size as
	// the hot queue walk.
	if acknowledgments, ok := d.store.(state.EventAcknowledgmentStore); ok {
		if _, err := acknowledgments.ExpireEventAcknowledgments(ctx, d.batchSize); err != nil {
			d.log.Warn("drain: expire event acknowledgments", "err", err)
		}
	}
	if reclaimer, ok := d.store.(expiredInvocationReclaimer); ok {
		reclaimed, err := reclaimer.RequeueExpiredInvocations(ctx, d.now(), d.batchSize)
		if err != nil {
			d.log.Warn("drain: reclaim expired invocations", "err", err)
		} else if reclaimed > 0 {
			d.log.Warn("drain: reclaimed expired invocations", "count", reclaimed)
		}
	}
}

// walkDue lists and dispatches the due invocations this node may claim.
func (d *Drain) walkDue(ctx context.Context) {
	// Walk the due backlog (ADR-20261101091437). Rows this scheduler cannot
	// dispatch now (an account at its async cap, an app past its share or
	// behind a busy queue lane) stay pending with an unchanged due_at, so a
	// walk that always restarted at the head listed them again every tick
	// and never reached the rows behind them. Each tick lists the head of the
	// backlog and resumes the rest of its walk where the previous tick
	// stopped.
	//
	// Tenant fairness (ADR-20261027160930): rows go round-robin across their
	// apps onto the shared pool, and the walk lists the next page without
	// waiting for this one. A row whose app is past its share waits for the
	// end of the walk, so it cannot hold the pages behind it.
	var tick sync.WaitGroup
	var extra []state.Invocation
	if pager, paged := d.store.(dueInvocationPager); paged {
		extra = d.walkDueBacklog(ctx, pager, &tick)
	} else {
		extra = d.walkDueFromHead(ctx, &tick)
	}
	// Rows past their app's share take the slots left free beyond the others'
	// share, until the tick's wait ends; the rest stay pending for a later
	// tick. Dispatches still running then finish in the background.
	until := time.Now().Add(drainTickWait)
	for _, inv := range extra {
		d.handOff(ctx, inv, true, until, &tick)
	}
	waitTick(ctx, &tick, until)
}

func (d *Drain) tickExclusiveOperations(ctx context.Context) {
	owners, ok := d.store.(state.ExclusiveWorkStore)
	if !ok || d.engine == nil {
		if d.ops != nil {
			d.ops.SetExclusiveOperationDueCandidates(0)
		}
		return
	}
	rows, err := owners.ListDueExclusiveOperations(ctx, min(d.batchSize, api.MaxExclusiveInspectionRows))
	if err != nil {
		if d.ops != nil {
			d.ops.SetExclusiveOperationDueCandidates(0)
		}
		d.log.WarnContext(ctx, "exclusive operation scan failed", "err", err)
		return
	}
	if d.ops != nil {
		d.ops.SetExclusiveOperationDueCandidates(len(rows))
	}
	for _, op := range rows {
		if err := ctx.Err(); err != nil {
			return
		}
		d.dispatchExclusiveOperation(ctx, owners, op)
	}
}

func deferOrFailExclusiveLookup(ctx context.Context, owners state.ExclusiveWorkStore, op state.ExclusiveOperation, err error, reason string) string {
	if ctx.Err() != nil {
		return "retry"
	}
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrInvalidArgument) || errors.Is(err, state.ErrConflict) {
		_ = owners.FailPendingExclusiveOperation(ctx, op.AccountID, op.ID, reason)
		return "failed"
	}
	_ = owners.DeferPendingExclusiveOperation(ctx, op.AccountID, op.ID, reason)
	return "retry"
}

func (d *Drain) dispatchExclusiveOperation(ctx context.Context, owners state.ExclusiveWorkStore, op state.ExclusiveOperation) {
	dispatchOutcome := "failed"
	defer func() {
		if d.ops != nil {
			d.ops.ObserveExclusiveOperationDispatch(dispatchOutcome)
		}
	}()
	// ADR-20261023115741: exclusive operations switched off for the account
	// stay queued; the next tick decides again.
	if !d.engine.appIDCapabilityAllowed(ctx, op.AppID, "managed-exclusive-operations") {
		dispatchOutcome = "capability_held"
		return
	}
	if op.JobID != "" {
		dispatchOutcome = d.dispatchExclusiveJobOperation(ctx, owners, op)
		return
	}
	var requestKind struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(op.Request, &requestKind) == nil && (requestKind.Kind == "app_task" || requestKind.Kind == "command_cron") {
		dispatchOutcome = d.dispatchExclusiveAppTaskOperation(ctx, owners, op)
		return
	}
	var accepted api.InvokeRequest
	if err := json.Unmarshal(op.Request, &accepted); err != nil {
		_ = owners.FailPendingExclusiveOperation(ctx, op.AccountID, op.ID, "accepted request is invalid")
		return
	}
	app, err := d.store.AppByID(ctx, op.AppID)
	if err != nil {
		dispatchOutcome = deferOrFailExclusiveLookup(ctx, owners, op, err, "application is unavailable")
		return
	}
	scope := state.DefaultEnvScope
	if app.ProjectID != "" {
		scope = "production"
	}
	if op.Policy.EnvironmentID != "" {
		environments, ok := d.store.(interface {
			ProjectEnvironmentByID(context.Context, string) (state.ProjectEnvironment, error)
		})
		if !ok {
			_ = owners.FailPendingExclusiveOperation(ctx, op.AccountID, op.ID, "environment registry is unavailable")
			return
		}
		env, e := environments.ProjectEnvironmentByID(ctx, op.Policy.EnvironmentID)
		if e != nil {
			dispatchOutcome = deferOrFailExclusiveLookup(ctx, owners, op, e, "environment is unavailable")
			return
		}
		if env.AccountID != op.AccountID || env.ProjectID != app.ProjectID {
			_ = owners.FailPendingExclusiveOperation(ctx, op.AccountID, op.ID, "environment is unavailable")
			return
		}
		scope = env.Slug
	}
	inv := state.Invocation{ID: op.ID, AppID: op.AppID, AccountID: op.AccountID, PlatformTenantID: op.PlatformTenantID, Source: state.InvocationExclusiveOperation,
		Method: accepted.Method, Path: accepted.Path, Payload: accepted.Payload, Headers: accepted.Headers}
	if inv.Method == "" {
		inv.Method = "POST"
	}
	if inv.Path == "" {
		inv.Path = "/"
	}
	if d.gateway == nil {
		_ = owners.DeferPendingExclusiveOperation(ctx, op.AccountID, op.ID, "invocation delivery is temporarily unavailable")
		dispatchOutcome = "retry"
		return
	}
	inv, version, err := state.ResolveInvocationVersion(ctx, d.store, inv)
	if err != nil {
		dispatchOutcome = deferOrFailExclusiveLookup(ctx, owners, op, err, "accepted deployment version is unavailable")
		return
	}
	coordinated, err := d.engine.EnsureWakeForDeployment(ctx, op.AppID, version.DeploymentID, scope, TriggerInvocation)
	if err == nil {
		err = coordinated.Err
	}
	var wake WakeResult
	if err == nil && coordinated.Instance != nil {
		wake = WakeResult{InstanceID: coordinated.Instance.InstanceID, NodeID: coordinated.Instance.NodeID,
			DeploymentID: coordinated.Instance.DeploymentID, WakeID: coordinated.Instance.WakeID,
			Port: int(coordinated.Instance.Port), Identity: coordinated.Instance.Identity}
	}
	if err != nil || wake.AtCapacity || wake.InstanceID == "" || wake.NodeID == "" || wake.WakeID == "" || (version.DeploymentID != "" && wake.DeploymentID != version.DeploymentID) {
		if errors.Is(err, ErrPermanentWake) || errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrInvalidArgument) {
			_ = owners.FailPendingExclusiveOperation(ctx, op.AccountID, op.ID, "application cannot be woken")
		} else {
			_ = owners.DeferPendingExclusiveOperation(ctx, op.AccountID, op.ID, "worker is temporarily unavailable")
			dispatchOutcome = "retry"
		}
		return
	}
	incarnation := state.ExclusiveIncarnation(state.Instance{ID: wake.InstanceID, WakeID: wake.WakeID, NodeID: wake.NodeID})
	claim, err := owners.ClaimExclusiveOperation(ctx, op.AccountID, op.ID, incarnation)
	if err != nil {
		dispatchOutcome = "retry"
		if errors.Is(err, state.ErrQuotaExceeded) {
			_ = owners.DeferPendingExclusiveOperation(ctx, op.AccountID, op.ID, "account async capacity is full")
		}
		return
	}
	inv.ExclusiveClaim = &claim
	prewoken, ok := d.gateway.(prewokenGatewaySynth)
	if !ok {
		_ = owners.FailExclusiveOperation(ctx, claim, "gateway cannot preserve the claimed worker target")
		return
	}
	workerCtx, cancel := context.WithCancel(ctx)
	stopRenewal := make(chan struct{})
	finished := make(chan struct{})
	failure := make(chan error, 1)
	var claimMu sync.Mutex
	currentClaim := claim
	interval := time.Duration(op.Policy.LeaseSeconds) * time.Second / 3
	if interval < time.Second {
		interval = time.Second
	}
	go func() {
		defer close(finished)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopRenewal:
				return
			case <-workerCtx.Done():
				return
			case <-ticker.C:
				claimMu.Lock()
				current := currentClaim
				claimMu.Unlock()
				next, e := owners.RenewExclusiveOperation(workerCtx, current)
				if e != nil {
					if d.ops != nil {
						outcome := "error"
						if errors.Is(e, exclusivework.ErrStaleOwner) {
							outcome = "lost"
						}
						d.ops.ObserveExclusiveOperationLeaseRenewal(outcome)
					}
					select {
					case failure <- e:
					default:
					}
					cancel()
					return
				}
				if d.ops != nil {
					d.ops.ObserveExclusiveOperationLeaseRenewal("renewed")
				}
				claimMu.Lock()
				currentClaim = next
				claimMu.Unlock()
			}
		}
	}()
	dispatched, invokeErr := prewoken.InvokeWithWake(workerCtx, op.AppID, inv, wake)
	close(stopRenewal)
	<-finished
	cancel()
	claimMu.Lock()
	claim = currentClaim
	claimMu.Unlock()
	select {
	case <-failure:
		d.log.InfoContext(ctx, "exclusive operation lost ownership", "operation_id", op.ID)
		dispatchOutcome = "lost_owner"
		return
	default:
	}
	if invokeErr != nil {
		reason := "operation delivery failed"
		retry := !errors.Is(invokeErr, ErrPermanentInvoke)
		if retry {
			dispatchOutcome = "retry"
		}
		if err := func() error {
			if retry {
				return owners.RetryExclusiveOperation(ctx, claim, reason)
			}
			return owners.FailExclusiveOperation(ctx, claim, reason)
		}(); err != nil && !errors.Is(err, exclusivework.ErrStaleOwner) {
			d.log.WarnContext(ctx, "exclusive operation failure transition", "operation_id", op.ID, "err", err)
		}
		return
	}
	result, effects, decodeErr := decodeOperationResult(dispatched.Result)
	if decodeErr != nil {
		_ = owners.FailExclusiveOperation(ctx, claim, "invalid operation result or result exceeded platform limit")
		return
	}
	if err := owners.CommitExclusiveOperation(ctx, claim, result, effects); err != nil && !errors.Is(err, exclusivework.ErrStaleOwner) {
		if errors.Is(err, state.ErrInvalidArgument) {
			_ = owners.FailExclusiveOperation(ctx, claim, "invalid operation effects or destination unavailable")
		} else {
			_ = owners.RetryExclusiveOperation(ctx, claim, "operation commit temporarily unavailable")
			dispatchOutcome = "retry"
		}
		d.log.WarnContext(ctx, "exclusive operation commit failed", "operation_id", op.ID, "err", err)
	} else if errors.Is(err, exclusivework.ErrStaleOwner) {
		dispatchOutcome = "lost_owner"
	} else {
		dispatchOutcome = "completed"
	}
}

func (d *Drain) queueSourceBound(ctx context.Context, inv state.Invocation, cache map[string][]sqlc.Trigger) bool {
	triggers, ok := cache[inv.AppID]
	if !ok {
		var err error
		triggers, err = d.store.ListTriggersForApp(ctx, inv.AppID)
		if err != nil {
			// Fail open: a binding lookup outage must not strand generic
			// queue traffic. The next tick retries the lookup.
			d.log.Warn("drain: queue binding lookup failed", "app_id", inv.AppID, "err", err)
			cache[inv.AppID] = nil
			return false
		}
		cache[inv.AppID] = triggers
	}
	return queueInvocationHasBoundTrigger(inv, triggers)
}

func queueInvocationHasBoundTrigger(inv state.Invocation, triggers []sqlc.Trigger) bool {
	sharedQueueTriggers := 0
	for _, trigger := range triggers {
		if trigger.Kind != string(api.TriggerKindQueue) || !trigger.Enabled || !trigger.Source.Valid ||
			trigger.Source.String != string(inv.Source) {
			continue
		}
		if inv.Source == state.InvocationDelayedTask {
			return true
		}
		if trigger.QueueBindingScope != "" && trigger.QueueBindingScope != inv.DeploymentScope {
			continue
		}
		if trigger.QueueBindingScope == "" {
			sharedQueueTriggers++
		}
		if inv.QueueBindingID != "" {
			bindingID, err := uuid.Parse(inv.QueueBindingID)
			if err == nil && trigger.QueueBindingID.Valid && trigger.QueueBindingID.Bytes == bindingID {
				return true
			}
			continue
		}
		if trigger.QueueBindingScope != "" {
			continue
		}
		if inv.QueueName != "" && trigger.Slug == inv.QueueName {
			return true
		}
	}
	// The legacy shared-queue poller owns an unnamed, unbound queue row only
	// when it is the sole shared queue trigger. With multiple named consumers,
	// its SQL candidate query deliberately leaves that row to the generic drain.
	return inv.Source == state.InvocationQueue && inv.QueueBindingID == "" && inv.QueueName == "" &&
		inv.WorkPolicyName == "" && sharedQueueTriggers == 1
}

// dispatchOne is per-row. The lifecycle:
//
//  1. ClaimInvocation (pending → dispatching, lease, attempts++).
//  2. engine.Wake (idempotent — may return an existing RUNNING instance).
//  3. StampInstanceInvocation — write the live handle onto the row
//     so the meter's CountInstanceInvocationsInMinute join lands.
//  4. gateway.Invoke (delivers envelope through wake gate).
//  5. CompleteInvocation (state → completed; result blob attached).
//
// Errors branch on transient vs permanent: transient = retryAfter 5s
// (Claim → re-set to pending); permanent = terminal failed. The
// gateway is responsible for surfacing ErrPermanentInvoke when the
// underlying HTTP status is 4xx; the engine's Wake surfaces
// ErrPermanentWake on no-such-app / no-live-deployment.
func (d *Drain) dispatchOne(ctx context.Context, inv state.Invocation) {
	// All schedulers can see the shared durable queue. Resolve ownership
	// before claiming so an owner-less control-plane scheduler cannot steal
	// work from the compute-local scheduler that can actually wake the app.
	app, err := d.store.AppByID(ctx, inv.AppID)
	if err != nil {
		d.log.Warn("drain: resolve app owner", "inv", inv.ID, "app_id", inv.AppID, "err", err)
		return
	}
	if !d.engine.ownsApp(app) {
		return
	}
	cronPath, cronStopped := d.cronRunTarget(ctx, inv)
	if cronStopped {
		if _, err := d.store.CancelPendingInvocation(ctx, inv.ID); err != nil && !errors.Is(err, state.ErrNotFound) {
			d.log.Warn("drain: cancel a removed or stopped cron's run", "inv", inv.ID, "err", err)
		}
		return
	}
	if err := d.financialAdmission(ctx, d.store, app, inv.DeploymentScope, "", d.engine.financialBudgetNow()); err != nil {
		// Keep pending work and its attempt count intact. A held budget is
		// an admission decision, not a failed customer execution. The row
		// moves back by a minute (ADR-20261031100001): left due, a held
		// app's rows stayed at the head of every walk, and a walk's 2,048
		// rows of them hid other tenants' work behind them.
		_ = d.store.FailInvocation(ctx, inv.ID, "held by the app's compute budget", financialHoldDeferral, 0)
		d.log.Debug("drain: preview budget admission deferred", "inv", inv.ID, "app_id", app.ID)
		return
	}
	// A billing subject at its monthly spend cap refuses the wake (HTTP 402).
	// Its pending work waits, as its queued job tasks do (ADR-1162 amendment
	// 2026-11-03): retrying the refusal spent the row's attempts and
	// dead-lettered crons, delayed tasks and webhooks the customer had not
	// lost. The row moves back by a minute without spending an attempt.
	if d.engine.spendCapReached(ctx, d.engine.spendCapSubject(ctx, app)) {
		_ = d.store.FailInvocation(ctx, inv.ID, "held by the spend cap", financialHoldDeferral, 0)
		d.log.Debug("drain: spend cap reached; deferred", "inv", inv.ID, "app_id", app.ID)
		return
	}
	// ADR-20261023115741: a capability switched off for the account holds
	// its work. The row is deferred without spending its delivery budget, so
	// it resumes intact when the flag is on again.
	if capability := invocationCapability(inv); !d.engine.appCapabilityAllowed(ctx, app, capability) {
		_ = d.store.FailInvocation(ctx, inv.ID, "capability "+capability+" is not released", capabilityDeferral, 0)
		d.log.Debug("drain: capability off; deferred", "inv", inv.ID, "app_id", app.ID, "capability", capability)
		return
	}
	// /invoke is an HTTP/request primitive. Worker and job apps have no
	// request listener, so an async/webhook/replay row targeting one can never
	// become deliverable. Terminalise legacy rows here as a defence-in-depth
	// backstop; apid rejects new rows before enqueue.
	if (inv.Source == state.InvocationAsyncInvoke || inv.Source == state.InvocationInboundWebhook || inv.Source == state.InvocationReplay) && !app.AcceptsRequestInvocations() {
		errText := "request invocation is incompatible with worker/job workload"
		if err := d.store.FailInvocation(ctx, inv.ID, errText, 0, 0); err != nil {
			d.log.Warn("drain: reject incompatible invocation", "inv", inv.ID, "app_id", inv.AppID, "err", err)
			return
		}
		d.emitDone(ctx, inv, state.InvocationFailed)
		d.log.Warn("drain: incompatible invocation failed permanently", "inv", inv.ID, "app_id", inv.AppID, "workload_class", app.WorkloadClass, "execution_mode", app.Manifest.ExecutionMode)
		return
	}
	// 1. Delayed-task plan limits are admission limits, not dispatch
	// limits. Once apid has durably accepted a task, it is grandfathered
	// across plan changes. Re-counting pending work here also counts the
	// candidate itself: an app at exactly its limit would otherwise defer
	// every due task forever, so the backlog could never fall below the
	// limit that is blocking it.
	//
	// 2. Legacy/mirror account gate. Production normal delivery enrolls fresh
	// security generations after claim instead of trusting this cache.
	// The cron path has this (loop.go:580);
	// the drain needs it too because rows queued while the account was
	// Active may sit in 'pending' across a suspension (Free goes past
	// due → suspended). Cap+Activeness = the complete per-app gate.
	// 5-minute backoff is short enough that a reactivation lands within
	// a SLO; long enough that we don't churn cycles on a suspended
	// account.
	if (d.trafficRevocations == nil || isDebugMirrorReplay(inv)) && !d.isAccountActive(ctx, inv.AppID) {
		// budget=0: account-suspended deferral does not consume the row's
		// delivery budget because no app delivery was attempted.
		_ = d.store.FailInvocation(ctx, inv.ID, "account suspended", 5*time.Minute, 0)
		d.log.Info("drain: account suspended; deferred",
			"inv", inv.ID, "app_id", inv.AppID)
		return
	}
	// Maintenance mode answers every request 503 without a wake; queued,
	// async and cron deliveries woke the app anyway (prod hunt r81). Hold
	// them, without spending an attempt, until maintenance is turned off.
	if app.MaintenanceMode {
		_ = d.store.FailInvocation(ctx, inv.ID, "app in maintenance mode; delivery held", time.Duration(api.EdgeRuleMaintenanceRetryAfterSeconds)*time.Second, 0)
		d.log.Debug("drain: app in maintenance; deferred", "inv", inv.ID, "app_id", inv.AppID)
		return
	}
	// 3. Claim. An app whose invocations may run past 30 s holds a lease
	// that outlasts the run; an expired lease would requeue the invocation
	// while its handler still ran (ADR-1180). Its delivery runs in the
	// background so it cannot hold this tick.
	timeout := state.AsyncInvocationTimeout(ctx, d.store, app)
	leaseSeconds := d.wakeLeaseSeconds
	release := func() {}
	if timeout > api.AsyncInvocationTimeoutFloor {
		// A renewed claim keeps the ordinary lease, so a crashed
		// scheduler's invocation is requeued within one lease. A store
		// that cannot renew falls back to a lease sized to the run.
		if !d.renewsInvocationLease(inv) {
			leaseSeconds = int(api.AsyncInvocationLease(timeout) / time.Second)
		}
		var ok bool
		if release, ok = d.acquireLongDispatch(inv); !ok {
			return
		}
	}
	cap := d.accountAsyncCap(ctx, inv)
	if rehearsalDispatchBlocked(ctx, d.store, inv, d.log) {
		release()
		return
	}
	claimed, err := d.store.ClaimInvocationWithCap(ctx, inv.ID, "", leaseSeconds, cap)
	if err != nil {
		release()
		if errors.Is(err, state.ErrQuotaExceeded) {
			// Per-account cap hit (ADR-134 PR-B). Leave the row
			// in 'pending' so the next tick retries after a
			// sibling completes. Counting it as a 'skip' here
			// keeps the drain from looping hot on a full cap.
			d.log.Info("drain: account async cap hit; deferring claim",
				"inv", inv.ID, "app_id", inv.AppID, "cap", cap)
			return
		}
		// Already-claimed (MemStore ErrNotFound, PgStore race): the
		// "skip locked" path caught us on the next LIST. Skip.
		return
	}
	// Use the post-claim row for attempt-aware retry/dead-letter decisions.
	// ClaimInvocation increments attempts atomically; keeping the pre-claim
	// snapshot here would delay the terminal callback by one delivery cycle.
	if cronPath != "" {
		claimed.Path = cronPath
	}
	if timeout > api.AsyncInvocationTimeoutFloor {
		go func() {
			defer release()
			d.deliverClaimed(ctx, claimed, timeout)
		}()
		return
	}
	d.deliverClaimed(ctx, claimed, timeout)
}

// acquireLongDispatch reserves a background delivery slot for an invocation
// of a long-timeout app (ADR-1180). A FIFO queue message also takes its
// app's queue lane, so the app's next message waits for this one. It
// returns false when no slot or lane is free; the row stays pending.
func (d *Drain) acquireLongDispatch(inv state.Invocation) (func(), bool) {
	fifo := inv.Source == state.InvocationQueue && inv.WorkPolicyName == ""
	if fifo {
		d.longMu.Lock()
		if d.longQueueApps[inv.AppID] {
			d.longMu.Unlock()
			return nil, false
		}
		if d.longQueueApps == nil {
			d.longQueueApps = map[string]bool{}
		}
		d.longQueueApps[inv.AppID] = true
		d.longMu.Unlock()
	}
	releaseLane := func() {
		if fifo {
			d.longMu.Lock()
			delete(d.longQueueApps, inv.AppID)
			d.longMu.Unlock()
		}
	}
	if d.longSlots == nil {
		return releaseLane, true
	}
	select {
	case d.longSlots <- struct{}{}:
		return func() { <-d.longSlots; releaseLane() }, true
	default:
		releaseLane()
		return nil, false
	}
}

// deliverClaimed wakes the app, delivers a claimed invocation and records
// its outcome. timeout is how long the invocation may run (ADR-1180).
func (d *Drain) deliverClaimed(ctx context.Context, inv state.Invocation, timeout time.Duration) {
	if d.deadLetterAsyncLoop(ctx, inv) {
		return
	}
	claimCtx, stopClaim := d.operationClaimContext(ctx, inv)
	defer stopClaim()
	if timeout > api.AsyncInvocationTimeoutFloor {
		// The synth client cuts an unmarked call at 30 s; this deadline
		// bounds the dispatch instead. Store writes keep ctx, so the
		// outcome is recorded after this.
		var cancelDispatch context.CancelFunc
		claimCtx, cancelDispatch = context.WithTimeout(withLongDispatch(claimCtx), api.AsyncInvocationDispatchTimeout(timeout))
		defer cancelDispatch()
	}
	// Every delivery renews its claim while it runs (ADR-1180,
	// ADR-20261027160930): an inline one can outlast the tick that started it
	// and, with a slow wake, its first lease.
	claimCtx, stopLease := d.keepInvocationLease(claimCtx, inv)
	defer stopLease()
	var err error
	d.observeScheduledClaim(inv)
	// Debug replays are mirror-only work. They carry a small set of
	// platform-owned metadata headers (the request body and credentials are
	// intentionally absent from request_telemetry), so let gatewayd-internal
	// select the matching ADR-125 rule and admit the shadow VM. Sending this
	// through the ordinary EnsureWake path would wake the source deployment
	// and turn a mirror replay into a customer invocation.
	if isDebugMirrorReplay(inv) {
		if d.gateway == nil {
			err := errors.New("sched: debug replay gateway is not configured")
			retryAfter := d.invocationRetryDelay(ctx, inv)
			budget := d.invocationAttemptBudget(ctx, inv)
			if failErr := d.store.FailInvocation(ctx, inv.ID, err.Error(), retryAfter, budget, failOutcome(err), state.WithInvocationClaim(inv)); failErr != nil {
				d.log.Warn("drain: fail debug replay without gateway", "inv", inv.ID, "err", failErr)
			}
			return
		}
		dispatched, err := d.gateway.Invoke(claimCtx, inv.AppID, inv)
		if err != nil {
			retryAfter := d.invocationRetryDelay(ctx, inv)
			if errors.Is(err, ErrPermanentInvoke) {
				retryAfter = 0
			}
			budget := d.invocationAttemptBudget(ctx, inv)
			failErr := d.store.FailInvocation(ctx, inv.ID, "debug replay: "+invocationErrorText(err), retryAfter, budget, failOutcome(err), state.WithInvocationClaim(inv))
			if failErr == nil && retryAfter == 0 {
				d.emitDone(ctx, inv, state.InvocationFailed)
			}
			if failErr == nil && retryAfter > 0 && budget > 0 && inv.Attempts >= budget {
				d.emitDeadLetter(ctx, inv, "dead_letter")
			}
			d.log.Warn("drain: debug replay", "inv", inv.ID, "err", err, "permanent", retryAfter == 0)
			return
		}
		if dispatched.InstanceID != "" {
			if err := d.stampInvocationInstance(ctx, inv, dispatched.InstanceID); err != nil {
				d.log.Warn("drain: stamp debug replay instance", "inv", inv.ID, "inst", dispatched.InstanceID, "err", err)
			}
		}
		if err := completeClaimedInvocation(ctx, d.store, inv, dispatched.Result); err != nil {
			d.log.Warn("drain: complete debug replay", "inv", inv.ID, "err", err)
			return
		}
		d.emitDone(ctx, inv)
		return
	}

	var version state.InvocationVersion
	var traffic *invocationTraffic
	var deliveryCtx context.Context
	deliveryCtx, inv, version, traffic, err = d.prepareInvocationTraffic(claimCtx, inv)
	if err != nil {
		retryAfter := d.invocationRetryDelay(ctx, inv)
		if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrInvalidArgument) || errors.Is(err, state.ErrConflict) {
			retryAfter = 0
		}
		budget := d.invocationAttemptBudget(ctx, inv)
		if retryAfter == 0 && !errors.Is(err, state.ErrNotFound) && !errors.Is(err, state.ErrInvalidArgument) && !errors.Is(err, state.ErrConflict) {
			retryAfter, budget = cronPlatformRetry(inv, retryAfter, budget)
		}
		if failErr := d.store.FailInvocation(ctx, inv.ID, "version pin: "+err.Error(), retryAfter, budget, failOutcome(err), state.WithInvocationClaim(inv), state.WithDispatchNotStarted()); failErr == nil && retryAfter == 0 {
			d.emitDone(ctx, inv, state.InvocationFailed)
		}
		return
	}
	defer traffic.close()
	// 3. EnsureWake coalesces same-app wake attempts while the bounded
	// dispatch pool lets different apps progress concurrently. Returns
	// the live instance handle on success; the drain stamps it onto the
	// row so the meter's per-instance count is non-zero for this minute.
	var wakeRes WakeResult
	if version.DeploymentID != "" {
		wakeRes, err = d.engine.Wake(deliveryCtx, inv.AppID, version.DeploymentID, version.Scope, TriggerInvocation)
		if err == nil && (wakeRes.AtCapacity || wakeRes.InstanceID == "" || wakeRes.DeploymentID != version.DeploymentID) {
			err = fmt.Errorf("%w: selected deployment is no longer wakeable", ErrPermanentWake)
		}
	} else {
		coord, wakeErr := d.awaitInvocationWake(WithScope(deliveryCtx, version.Scope), inv.AppID)
		err = wakeErr
		if err == nil && coord.Err != nil {
			err = coord.Err
		}
		if err == nil && coord.Instance == nil {
			err = errors.New("sched: ensure wake returned no instance")
		}
		if err == nil {
			wakeRes = WakeResult{InstanceID: coord.Instance.InstanceID, NodeID: coord.Instance.NodeID,
				DeploymentID: coord.Instance.DeploymentID, WakeID: coord.Instance.WakeID, Port: int(coord.Instance.Port)}
		}
	}
	if cause := context.Cause(deliveryCtx); cause != nil {
		err = cause
	}
	if err == nil {
		inv, err = d.verifyInvocationWake(deliveryCtx, inv, wakeRes, traffic)
	}
	if err == nil && traffic != nil {
		deliveryCtx, err = traffic.handoff(deliveryCtx)
	}
	if err != nil {
		retryAfter := d.invocationRetryDelay(ctx, inv)
		// Permanent wake errors short-circuit to state='failed' — a
		// missing app, a deleted account, or a PARKED app will not
		// recover by waiting 5s. The engine
		// wraps the cause; we use errors.Is so the sentinels survive
		// any future fmt.Errorf wrapping.
		budget := d.invocationAttemptBudget(ctx, inv)
		if errors.Is(err, ErrPermanentWake) {
			retryAfter = 0
		} else {
			retryAfter, budget = cronPlatformRetry(inv, retryAfter, budget)
		}
		failErr := d.store.FailInvocation(ctx, inv.ID, "wake: "+err.Error(), retryAfter, budget, failOutcome(err), state.WithInvocationClaim(inv), state.WithDispatchNotStarted())
		d.observeScheduledFailure(inv, retryAfter, budget, failErr, err)
		if failErr == nil && retryAfter > 0 && budget > 0 && inv.Attempts >= budget {
			d.emitDeadLetter(ctx, inv, "dead_letter")
		}
		d.log.Warn("drain: wake", "inv", logsanitize.Field(inv.ID), "err", logsanitize.FieldAny(err), "permanent", retryAfter == 0)
		return
	}
	// Operation progress authority must be bound before customer code runs.
	// Ordinary invocation stamps retain their metering-only behavior.
	if err := d.stampInvocationInstance(deliveryCtx, inv, wakeRes.InstanceID); err != nil {
		d.log.Warn("drain: stamp instance", "inv", logsanitize.Field(inv.ID), "inst", wakeRes.InstanceID, "err", dispatchErrorClass(err))
		if state.InvocationHasOperation(inv) {
			if failErr := d.store.FailInvocation(ctx, inv.ID, "bind operation instance: "+err.Error(), d.invocationRetryDelay(ctx, inv), d.invocationAttemptBudget(ctx, inv), failOutcome(err), state.WithClaimAttempt(inv.Attempts), state.WithDispatchNotStarted()); failErr != nil {
				d.log.Warn("drain: settle operation binding failure", "inv", logsanitize.Field(inv.ID), "err", dispatchErrorClass(failErr))
			}
			return
		}
	}
	// 5. Invoke (deliver envelope).
	if d.gateway == nil && traffic == nil {
		// No gateway (test seam): the drain still completes the
		// row so the meter gets its tick.
		if err := completeClaimedInvocation(ctx, d.store, inv, nil); err == nil {
			d.observeScheduledDispatch(inv, wire.DelayedTaskDispatchSuccess)
		}
		d.emitDone(ctx, inv)
		return
	}
	acknowledgmentToken, ackErr := d.prepareEventAcknowledgment(ctx, inv)
	if ackErr != nil {
		if failErr := d.store.FailInvocation(ctx, inv.ID, "prepare event acknowledgment: "+ackErr.Error(), d.invocationRetryDelay(ctx, inv), d.invocationAttemptBudget(ctx, inv), failOutcome(ackErr), state.WithInvocationClaim(inv)); failErr != nil {
			d.log.Warn("drain: event acknowledgment preparation failed", "inv", inv.ID, "err", failErr)
		}
		return
	}
	if acknowledgmentToken != "" {
		inv, ackErr = state.WithEventAcknowledgmentToken(inv, acknowledgmentToken)
		if ackErr != nil {
			d.log.Warn("drain: encode event acknowledgment", "inv", inv.ID, "err", ackErr)
			return
		}
	}
	var dispatched state.Invocation
	if d.gateway == nil {
		err = fmt.Errorf("%w: invocation gateway is not configured", trafficrevocation.ErrUnavailable)
	} else if prewoken, ok := d.gateway.(prewokenGatewaySynth); ok {
		dispatched, err = prewoken.InvokeWithWake(deliveryCtx, inv.AppID, inv, wakeRes)
	} else {
		dispatched, err = d.gateway.Invoke(deliveryCtx, inv.AppID, inv)
	}
	if cause := context.Cause(deliveryCtx); cause != nil {
		err = cause
	}
	if err == nil {
		err = traffic.verify()
	}
	if inv.Source == state.InvocationCron && inv.FailureRules != nil {
		if err == nil && dispatched.ResponseStatusCode == 0 {
			dispatched.ResponseStatusCode = http.StatusOK
		}
		if dispatched.ResponseStatusCode > 0 {
			d.settleCronWorkPolicyResponse(ctx, inv, dispatched, err)
			return
		}
		if err != nil && !errors.Is(err, ErrPermanentInvoke) {
			d.settleCronWorkPolicyUncertain(ctx, inv, err)
			return
		}
	}
	if err != nil {
		// The gateway's verdict decides first: permanent invoke errors
		// (the app's own 4xx or thrown handler) terminal-fail, transient
		// ones (network, platform 5xx) retry. applicationFailure then
		// retries or dead-letters the app's own failures on durable async
		// sources so none ends as a plain, unreplayable failure.
		retryAfter := d.invocationRetryDelay(ctx, inv)
		if errors.Is(err, ErrPermanentInvoke) {
			retryAfter = 0
		}
		retryAfter = asyncTimeoutRetryDelay(inv, err, retryAfter)
		budget := d.invocationAttemptBudget(ctx, inv)
		retryAfter, budget = d.applicationFailure(ctx, inv, err, retryAfter, budget)
		if errors.Is(err, ErrDispatchRefused) {
			retryAfter, budget = cronPlatformRetry(inv, retryAfter, budget)
		}
		failErr := d.store.FailInvocation(ctx, inv.ID, "invoke: "+invocationErrorText(err), retryAfter, budget, failOutcome(err), state.WithInvocationClaim(inv))
		d.observeScheduledFailure(inv, retryAfter, budget, failErr, err)
		if failErr == nil && retryAfter == 0 {
			d.emitDone(ctx, inv, state.InvocationFailed)
		}
		if failErr == nil && retryAfter > 0 && budget > 0 && inv.Attempts >= budget {
			d.emitDeadLetter(ctx, inv, "dead_letter")
		}
		d.log.Warn("drain: invoke", "inv", logsanitize.Field(inv.ID), "inst", wakeRes.InstanceID, "err", err, "permanent", retryAfter == 0)
		return
	}
	if acknowledgmentToken != "" && dispatched.ResponseStatusCode == http.StatusAccepted {
		// Stop scheduler renewal before handing the lease to the consumer.
		stopLease()
		if _, err := d.store.(state.EventAcknowledgmentStore).AcceptEventAcknowledgment(ctx, inv, acknowledgmentToken); err != nil {
			d.log.Warn("drain: event acknowledgment handoff uncertain", "inv", inv.ID, "err", err)
		}
		return
	}
	// 6. Complete.
	err = completeWithRetry(ctx, func(ctx context.Context) error {
		return completeDispatchedInvocation(ctx, d.store, inv, dispatched.Result, dispatched.ResolvedDeploymentID)
	}, func(attempt int, err error) {
		d.log.Warn("drain: complete retrying", "inv", logsanitize.Field(inv.ID), "attempt", attempt, "err", err)
	})
	if err != nil {
		// pgstore.ErrNotFound would mean someone else completed
		// first; drain does NOT have to retry — the row is in a
		// terminal state and the meter join will see it. Any other error
		// outlived the retries: the row stays dispatching and the lease
		// sweep delivers it again.
		d.log.Warn("drain: complete", "inv", logsanitize.Field(inv.ID), "err", err)
		return
	}
	d.observeScheduledDispatch(inv, wire.DelayedTaskDispatchSuccess)
	d.emitDone(ctx, inv)
}

func (d *Drain) settleCronWorkPolicyResponse(ctx context.Context, inv, response state.Invocation, dispatchErr error) {
	status := response.ResponseStatusCode
	decision := workpolicy.Evaluate(inv.FailureRules, workpolicy.Evidence{
		Succeeded:   status < http.StatusBadRequest,
		OutcomeCode: response.OutcomeCode,
		HTTPStatus:  status,
	})
	if decision.Action == "complete" {
		store, ok := d.store.(state.ClassifiedInvocationCompletionStore)
		if !ok {
			d.log.Error("drain: classified cron completion is unsupported by store", "inv", logsanitize.Field(inv.ID))
			if err := d.store.CompleteInvocation(ctx, inv.ID, response.Result); err != nil {
				d.log.Warn("drain: complete classified cron invocation fallback", "inv", logsanitize.Field(inv.ID), "err", err)
			}
			d.emitDone(ctx, inv)
			return
		}
		if err := store.CompleteInvocationWithWorkClassification(ctx, inv.ID, response.Result, decision, response.OutcomeCode); err != nil {
			d.log.Warn("drain: complete classified cron invocation", "inv", logsanitize.Field(inv.ID), "err", err)
			return
		}
		d.observeScheduledDispatch(inv, wire.CronDeliverySuccess)
		d.emitDone(ctx, inv)
		return
	}

	retryAfter := time.Duration(0)
	budget := 0
	var message string
	if dispatchErr != nil {
		message = "invoke: " + invocationErrorText(dispatchErr)
	} else {
		message = fmt.Sprintf("scheduled outcome %q classified as %s", response.OutcomeCode, decision.Action)
	}
	if decision.Action == "retry" {
		retryAfter = d.invocationRetryDelay(ctx, inv)
		budget = d.invocationAttemptBudget(ctx, inv)
	}
	options := []state.FailOption{
		state.WithInvocationClaim(inv),
		state.WithWorkClassification(decision, response.OutcomeCode),
	}
	if err := d.store.FailInvocation(ctx, inv.ID, message, retryAfter, budget, options...); err != nil {
		d.log.Warn("drain: fail classified cron invocation", "inv", logsanitize.Field(inv.ID), "action", decision.Action, "err", err)
		return
	}
	d.observeScheduledFailure(inv, retryAfter, budget, nil, ErrAppAnswered)
	if retryAfter == 0 {
		d.emitDone(ctx, inv, state.InvocationFailed)
	} else if budget > 0 && inv.Attempts >= budget {
		d.emitDeadLetter(ctx, inv, "dead_letter")
	}
}

func (d *Drain) settleCronWorkPolicyUncertain(ctx context.Context, inv state.Invocation, dispatchErr error) {
	decision := workpolicy.Evaluate(inv.FailureRules, workpolicy.Evidence{Uncertain: true})
	retryAfter, budget := time.Duration(0), 0
	if decision.Action == "retry" {
		retryAfter = d.invocationRetryDelay(ctx, inv)
		budget = d.invocationAttemptBudget(ctx, inv)
	}
	options := []state.FailOption{
		state.WithInvocationClaim(inv),
		state.WithWorkClassification(decision, ""),
	}
	if decision.Action == "hold" {
		options = append(options, state.WithOutcome(state.OutcomeUncertain))
	}
	if err := d.store.FailInvocation(ctx, inv.ID, "invoke receipt uncertain: "+dispatchErr.Error(), retryAfter, budget, options...); err != nil {
		d.log.Warn("drain: settle uncertain cron invocation", "inv", logsanitize.Field(inv.ID), "action", decision.Action, "err", err)
		return
	}
	d.observeScheduledFailure(inv, retryAfter, budget, nil, dispatchErr)
	if decision.Action == "hold" {
		d.emitDone(ctx, inv, state.InvocationFailed)
	} else if budget > 0 && inv.Attempts >= budget {
		d.emitDeadLetter(ctx, inv, "dead_letter")
	}
}

func completeClaimedInvocation(ctx context.Context, store state.Store, inv state.Invocation, result json.RawMessage) error {
	if inv.Source == state.InvocationAsyncInvoke || inv.Source == state.InvocationReplay {
		if claimed, ok := store.(state.InvocationClaimCompletionStore); ok {
			return claimed.CompleteInvocationClaim(ctx, inv.ID, state.InvocationClaim{Attempt: inv.Attempts, ReplayGeneration: inv.ReplayGeneration}, result)
		}
	}
	if inv.WorkPolicyName != "" || state.InvocationHasOperation(inv) {
		return store.CompleteKeyedInvocation(ctx, inv.ID, inv.Attempts, result)
	}
	return store.CompleteInvocation(ctx, inv.ID, result)
}

func completeDispatchedInvocation(ctx context.Context, store state.Store, inv state.Invocation, result json.RawMessage,
	deploymentID string) error {
	if inv.Source == state.InvocationQueue && inv.QueueBindingID != "" && deploymentID != "" {
		if pullStore, ok := store.(state.EnvironmentGitOpsPullQueueCompletionStore); ok {
			return pullStore.CompleteEnvironmentGitOpsPullQueueDelivery(ctx, inv.ID, inv.Attempts, deploymentID, result)
		}
	}
	return completeClaimedInvocation(ctx, store, inv, result)
}

// observeScheduledClaim records first-claim lag for delayed tasks and HTTP
// cron runs, measured from the requested or scheduled time. A manual cron
// run is measured from its request.
func (d *Drain) observeScheduledClaim(inv state.Invocation) {
	if inv.Attempts != 1 || (inv.Source != state.InvocationDelayedTask && inv.Source != state.InvocationCron) {
		return
	}
	scheduledAt := inv.DueAt
	if inv.ScheduledAt != nil {
		scheduledAt = *inv.ScheduledAt
	}
	if inv.Source == state.InvocationCron {
		d.ops.ObserveCronScheduleLag(d.now().Sub(scheduledAt))
		return
	}
	d.ops.ObserveDelayedTaskScheduleLag(d.now().Sub(scheduledAt))
}

// observeScheduledFailure counts a failed delivery attempt. cause is the
// delivery error; a final failure the app answered counts as app_error for
// crons (delayed tasks keep failed).
func (d *Drain) observeScheduledFailure(inv state.Invocation, retryAfter time.Duration, budget int, failErr, cause error) {
	if failErr != nil {
		return
	}
	outcome := wire.DelayedTaskDispatchRetry
	if retryAfter == 0 {
		outcome = wire.DelayedTaskDispatchFailed
		if errors.Is(cause, ErrAppAnswered) {
			outcome = wire.CronDeliveryAppError
		}
	} else if budget > 0 && inv.Attempts >= budget {
		outcome = wire.DelayedTaskDispatchDeadLetter
	}
	d.observeScheduledDispatch(inv, outcome)
}

// observeScheduledDispatch counts a settled delivery attempt. Delayed tasks
// and HTTP crons share the outcome vocabulary (wire.CronDelivery*).
func (d *Drain) observeScheduledDispatch(inv state.Invocation, outcome string) {
	switch inv.Source {
	case state.InvocationDelayedTask:
		if outcome == wire.CronDeliveryAppError {
			outcome = wire.DelayedTaskDispatchFailed
		}
		d.ops.ObserveDelayedTaskDispatch(outcome)
	case state.InvocationCron:
		d.ops.ObserveCronDelivery(outcome)
	}
}

// isDebugMirrorReplay distinguishes the debugger's replay envelope from the
// existing POST /v1/invocations/{id}/replay surface, which must continue to
// invoke the source app normally. Headers are JSON in the durable row; a
// malformed envelope simply follows the normal invocation path and will be
// handled by the gateway's regular validation.
func isDebugMirrorReplay(inv state.Invocation) bool {
	if inv.Source != state.InvocationReplay || len(inv.Headers) == 0 {
		return false
	}
	var headers map[string]string
	if err := json.Unmarshal(inv.Headers, &headers); err != nil {
		return false
	}
	return headers[api.DebugReplayRequestIDHeader] != ""
}

// emitDone fires invocation_done so the dashboard SSE hook (a
// follow-up Move 2 PR) can light up. Today no listener subscribes;
// the channel is defined so the follow-up lands in one PR.
//
// The payload is built with json.Marshal rather than string
// concatenation to keep the CodeQL go/log-injection rules clean
// (the inputs are UUIDs so the bug is theoretical, but Marshal
// makes the audit story a no-op).
func (d *Drain) emitDone(ctx context.Context, inv state.Invocation, terminalState ...state.InvocationState) {
	if d.notifier == nil {
		return
	}
	finalState := state.InvocationCompleted
	if len(terminalState) > 0 {
		finalState = terminalState[0]
	}
	body, err := json.Marshal(map[string]string{
		"invocation_id": inv.ID,
		"app_id":        inv.AppID,
		"source":        string(inv.Source),
		"state":         string(finalState),
	})
	if err != nil {
		d.log.Warn("drain: marshal invocation_done", "inv", logsanitize.Field(inv.ID), "err", err)
		return
	}
	if err := d.notifier.Notify(ctx, db.NotifyInvocationDone, string(body)); err != nil && !errors.Is(err, context.Canceled) {
		d.log.Warn("drain: notify invocation_done", "inv", logsanitize.Field(inv.ID), "err", err)
	}
}

// isAccountActive is the suspended-account gate for the drain. Mirrors
// the cron loop's `if !acct.Active() { continue }` at loop.go:580 —
// rows queued while the account was Active may sit in 'pending' across
// a suspension; the drain must not dispatch them.
//
// Caching: a 5s TTL on `account_id → Active` drops the per-row
// AccountByID round-trip to one per batch per account. The TTL is
// shorter than the suspended-skip's 5-minute backoff so a reactivation
// is honoured within the next tick (1s safety ticker).
//
// Fail-open: a transient lookup error returns `true` (Active). The
// drain's Cron sibling uses the same fail-open stance — never block the
// platform on a Postgres hiccup. The cron path's fail-open is the
// reason this is also fail-open: the cron loop's gate is the only
// reason the cron path is one less spot-check away from a "kill switch"
// regression.
func (d *Drain) isAccountActive(ctx context.Context, appID string) bool {
	app, err := d.engine.Store().AppByID(ctx, appID)
	if err != nil {
		return true
	}
	if cached, ok := d.accts.get(app.AccountID); ok {
		return cached.active
	}
	acct, err := state.AppResourceAccount(ctx, d.engine.Store(), app)
	if err != nil {
		return true
	}
	d.accts.put(app.AccountID, acct.Active(), d.now().Add(5*time.Second))
	return acct.Active()
}

// invocationAttemptBudget returns the row override when present, otherwise
// the account plan's shared durable-invocation retry budget. ADR-134 applies
// that fallback to async, queue, delayed-task, cron, and replay rows; limiting
// it to queue rows allowed poisoned async invocations to retry forever.
//
// Plan caps rarely change (no churn from a healthy customer), so we
// don't cache the value here. The AccountByID round-trip is one extra
// store call per dispatched row; if this becomes hot, a TTL'd
// plan-cache keyed by account_id is the obvious follow-up.
//
// Lookup failures fall back to the platform-wide safety ceiling. This may be
// more generous than the account plan, but it remains finite: a control-plane
// outage cannot turn a poisoned invocation into an infinite retry loop.
func (d *Drain) invocationAttemptBudget(ctx context.Context, inv state.Invocation) int {
	requested := inv.RetryPolicy().MaxAttempts
	app, err := d.engine.Store().AppByID(ctx, inv.AppID)
	if err != nil {
		d.log.WarnContext(ctx, "invocationAttemptBudget: AppByID failed; using finite safety ceiling",
			"inv_id", logsanitize.Field(inv.ID), "app_id", logsanitize.Field(inv.AppID), "err", err)
		return api.EffectiveRetryMaxAttempts(requested, api.DurableRetryMaxAttempts)
	}
	requested = invocationRetryPolicy(inv, &app).MaxAttempts
	acct, err := state.AppResourceAccount(ctx, d.engine.Store(), app)
	if err != nil {
		d.log.WarnContext(ctx, "invocationAttemptBudget: AccountByID failed; using finite safety ceiling",
			"inv_id", logsanitize.Field(inv.ID), "app_id", logsanitize.Field(inv.AppID), "account_id", app.AccountID, "err", err)
		return api.EffectiveRetryMaxAttempts(requested, api.DurableRetryMaxAttempts)
	}
	return api.EffectiveRetryMaxAttempts(requested, api.MustLimitsFor(acct.Plan).MaxQueueAttempts)
}

// invocationRetryDelay applies the per-row exponential backoff curve when
// supplied and preserves the drain's configured fixed delay as the producer
// default for rows without an override. A plain HTTP cron fire makes one
// delivery attempt (ADR-20261026201726): zero ends it as failed rather than
// dead-lettered, and the next schedule boundary is its retry. The exception
// is a run Gregale refused before the app saw it; see cronPlatformRetry.
func (d *Drain) invocationRetryDelay(ctx context.Context, inv state.Invocation) time.Duration {
	if cronSingleAttempt(inv) {
		return 0
	}
	policy := inv.RetryPolicy()
	if policy.Zero() && state.IsEventDelivery(inv) {
		// Only a failed event delivery reads its app: the hot path never does.
		var app *state.App
		if found, err := d.engine.Store().AppByID(ctx, inv.AppID); err == nil {
			app = &found
		}
		policy = invocationRetryPolicy(inv, app)
	}
	if delay := policy.Backoff(inv.Attempts); delay > 0 {
		return delay
	}
	return time.Duration(d.retryAfterSeconds) * time.Second
}

// asyncTimeoutBackoff is the retry curve for an async invoke whose request
// timed out: the app received it and may still be running it, so the flat
// default delay started a second copy beside the first (prod 2026-11-15: a
// 45 s job behind a 30 s request timeout ran 6 times, ~32 s apart).
var asyncTimeoutBackoff = dispatch.RetryPolicy{BaseSeconds: 30, MaxSeconds: 900}

// asyncTimeoutRetryDelay stretches the retry delay of a timed-out async
// invoke without its own retry policy onto asyncTimeoutBackoff. Other
// sources, explicit policies and terminal failures keep retryAfter.
func asyncTimeoutRetryDelay(inv state.Invocation, err error, retryAfter time.Duration) time.Duration {
	// apid stamps the plan's max_attempts on every async invocation, so only
	// a declared delay curve counts as the caller's own policy. Checking the
	// whole policy for Zero left this backoff dead on prod: a 45 s job behind
	// a 30 s dispatch limit was retried 2/3/5/9/17 s after each timeout and
	// never completed (2026-11-19).
	if retryAfter <= 0 || inv.Source != state.InvocationAsyncInvoke || hasRetryDelayCurve(inv.RetryPolicy()) {
		return retryAfter
	}
	if !errors.Is(err, ErrDispatchTimeout) && !errors.Is(err, context.DeadlineExceeded) {
		return retryAfter
	}
	return max(retryAfter, asyncTimeoutBackoff.Backoff(inv.Attempts))
}

// hasRetryDelayCurve reports whether a retry policy declares its own delays;
// max_attempts alone does not.
func hasRetryDelayCurve(p dispatch.RetryPolicy) bool {
	return p.BaseSeconds != 0 || p.MaxSeconds != 0 || p.JitterSeconds != 0
}

// cronPlatformRetry lets a plain HTTP cron run that Gregale refused before
// the app received the request try again: the app has not seen it, so a
// retry cannot repeat its side effects (ADR-20261026201726 amendment
// 2026-10-29). Any other invocation, or a run on its last attempt, keeps
// the caller's retry decision.
func cronPlatformRetry(inv state.Invocation, retryAfter time.Duration, budget int) (time.Duration, int) {
	if !cronSingleAttempt(inv) || inv.Attempts >= api.CronPlatformAttempts {
		return retryAfter, budget
	}
	return time.Duration(inv.Attempts) * api.CronPlatformRetryDelay, api.CronPlatformAttempts
}

// invocationRetryPolicy is the policy that paces an invocation's retries
// (ADR-20261029190000). Event routing creates a delivery without one, so a
// delivery takes its app's retry policy (gregale.yaml retry_policy) when the
// app sets one, else the default event delivery backoff; with neither it
// retried every 5 s and was dead-lettered within two minutes. Every other
// row keeps its own policy, or the producer default when it has none.
func invocationRetryPolicy(inv state.Invocation, app *state.App) dispatch.RetryPolicy {
	policy := inv.RetryPolicy()
	if !policy.Zero() || !state.IsEventDelivery(inv) {
		return policy
	}
	maxSeconds := float64(api.EventDeliveryRetryMaxSeconds)
	if inv.WorkPolicyName != "" {
		// A pending delivery holds every younger one of its key, so a
		// keyed delivery backs off only to 30 s.
		maxSeconds = api.EventDeliveryKeyedRetryMaxSeconds
	}
	if app != nil {
		if appPolicy := app.RetryPolicy(); !appPolicy.Zero() {
			// The app's curve applies within bounds (ADR-20261031100001): an
			// app policy with no cap took the default event cap, and none may
			// wait past 5 minutes between attempts, or a keyed delivery could
			// hold its key for days.
			if appPolicy.MaxSeconds <= 0 {
				appPolicy.MaxSeconds = maxSeconds
			}
			appPolicy.MaxSeconds = min(appPolicy.MaxSeconds, float64(api.EventDeliveryRetryMaxSeconds))
			return appPolicy
		}
	}
	return dispatch.RetryPolicy{BaseSeconds: api.EventDeliveryRetryBaseSeconds,
		MaxSeconds: maxSeconds, JitterSeconds: api.EventDeliveryRetryJitter}
}

// cronRunOrphaned reports a queued cron run whose cron is gone. Every cron run
// is queued with its cron's id; deleting the cron sets it to NULL
// (invocations_cron_id_fkey), and a soft-deleted app's crons read as missing.
// DeleteCron cancels its own runs, but a cron removed by a deploy's
// gregale.yaml, a project apply or an app's deletion left its queued and
// retrying runs to reach the app (crons audit 2026-11-02).
//
// cronRunTarget also stops a run whose cron is disabled or suspended, and
// returns the cron's current path. Disabling a cron, or the suspension of an
// app without a live deployment, left its queued runs (those the spend cap or
// a budget held back, retries, manual runs) to reach the app, and a run
// queued before a path change was delivered to the old path (crons audit
// 2026-11-05). A read error other than not-found delivers the run as queued.
// A replay of a cron run is held to the same cron (ADR-20261026201726
// amendment 2026-12-10).
func (d *Drain) cronRunTarget(ctx context.Context, inv state.Invocation) (path string, stopped bool) {
	if inv.Source != state.InvocationCron && !state.IsCronReplay(inv) {
		return "", false
	}
	if inv.CronID == nil {
		return "", true
	}
	c, err := d.store.CronByID(ctx, *inv.CronID)
	if errors.Is(err, state.ErrNotFound) {
		return "", true
	}
	if err != nil {
		return "", false
	}
	if !c.Enabled || c.SuspendedReason != "" {
		return "", true
	}
	return c.Path, false
}

// financialHoldDeferral is how far a row of an app held by its compute
// budget moves back: out of the head of the walk, attempts untouched.
const financialHoldDeferral = time.Minute

// applicationFailure applies ADR-20261031100001 to a failed event delivery
// and, since its 2026-11-07 amendment, to every durable async source
// (state.RetriesApplicationFailures): async invocations, async routes,
// inbound webhooks, queue messages and delayed tasks. A handler that threw
// (the runner's 500) or asked to be retried (408, 429) retries with the
// invocation's backoff and is dead-lettered when its attempts run out; any
// other 4xx is final but dead-lettered at once, so it can be replayed after a
// fix. Before the amendment a thrown handler on those sources failed after
// one attempt with no dead letter, and an inbound provider that had already
// received 202 never sent the event again. Cron runs and exclusive operations
// keep the gateway's verdict, as does a failure the app's code did not return.
func (d *Drain) applicationFailure(ctx context.Context, inv state.Invocation, err error, retryAfter time.Duration, budget int) (time.Duration, int) {
	if state.IsSyncInvoke(inv) && errors.Is(err, ErrAppAnswered) {
		// A sync invoke's caller is answered with what the app returned, a
		// 5xx included, so the row ends on it. Retrying an app's 502 ran up
		// to 25 attempts after the CLI had given up, re-running the handler
		// each time (Hunt 33 H33-30). Platform failures still retry.
		return 0, budget
	}
	var appErr applicationStatusError
	if !state.RetriesApplicationFailures(inv) || !errors.As(err, &appErr) {
		return retryAfter, budget
	}
	delay := d.invocationRetryDelay(ctx, inv)
	if delay <= 0 {
		delay = time.Second
	}
	if appErr.status >= http.StatusInternalServerError || appErr.status == http.StatusRequestTimeout || appErr.status == http.StatusTooManyRequests {
		return delay, budget
	}
	// A budget the attempt has already reached makes FailInvocation
	// dead-letter the row instead of failing it.
	return delay, max(inv.Attempts, 1)
}

// retryAfterFor is retained as a compatibility wrapper for drain callers
// that predate the unified invocation retry policy helper.
func (d *Drain) retryAfterFor(inv state.Invocation) time.Duration {
	return d.invocationRetryDelay(context.Background(), inv)
}

// accountAsyncCap (ADR-134 PR-B) returns the per-plan cap on
// concurrent in-flight async invocations for the account owning
// inv. Resolved via the same AppByID → AccountByID → MustLimitsFor
// chain as invocationAttemptBudget. Returns 0 on any lookup error so
// the drain refuses to claim (the safe degrade — see comment on
// invocationAttemptBudget for the rationale).
func (d *Drain) accountAsyncCap(ctx context.Context, inv state.Invocation) int {
	app, err := d.engine.Store().AppByID(ctx, inv.AppID)
	if err != nil {
		d.log.WarnContext(ctx, "accountAsyncCap: AppByID failed; falling back to 0 cap",
			"inv_id", inv.ID, "app_id", inv.AppID, "err", err)
		return 0
	}
	acct, err := state.AppResourceAccount(ctx, d.engine.Store(), app)
	if err != nil {
		d.log.WarnContext(ctx, "accountAsyncCap: AccountByID failed; falling back to 0 cap",
			"inv_id", inv.ID, "app_id", inv.AppID, "account_id", app.AccountID, "err", err)
		return 0
	}
	return api.MustLimitsFor(acct.Plan).MaxAsyncInvocationsPerAccount
}

func (d *Drain) stampInvocationInstance(ctx context.Context, inv state.Invocation, instanceID string) error {
	if state.InvocationHasOperation(inv) {
		fenced, ok := d.store.(state.OperationExecutionStampStore)
		if !ok {
			return state.ErrConflict
		}
		return fenced.StampOperationExecutionAttempt(ctx, inv.ID, instanceID, inv.Attempts)
	}
	return d.store.StampInstanceInvocation(ctx, inv.ID, instanceID)
}
