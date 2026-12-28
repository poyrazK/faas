// Package webhook is the outbound webhook delivery dispatcher for
// cmd/schedd (issue #476 / ADR-076). It owns the durable queue
// drain + retry-with-backoff + DLQ-at-7
// state machine for app_webhook_deliveries rows.
//
// Architecture:
//
//   - cmd/schedd boots one Dispatcher goroutine alongside the cron
//     loop and the invocation drain. All three share the same
//     store + pool + auditor + slog logger.
//
//   - The Dispatcher's hot path is a 5-second ticker. Each tick:
//     1. Claims up to DefaultCap rows in a single FOR UPDATE
//     SKIP LOCKED transaction, interleaving due rows across
//     accounts before applying the batch cap.
//     2. For each claimed row, fires a goroutine that POSTs to
//     the customer's target_url via pkg/webhookout.Dispatcher
//     with the webhook HeaderSet.
//     3. After the HTTP attempt completes, the goroutine calls
//     MarkAppWebhookDelivery{Succeeded,Failed,Dead} based on
//     the outcome + retry budget.
//
//   - While a claim keeps finding due rows, each finished delivery wakes
//     another claim immediately, so a backlog drains at delivery speed
//     within the slot limit rather than at one DefaultCap batch per tick
//     (spec Appendix D V12 measured that ceiling at 6.2 deliveries/s).
//     An empty claim hands pacing back to the ticker once none of this
//     dispatcher's deliveries is still running; until then the in-flight
//     caps may be what held due rows back (see settleBacklog).
//
//   - A process-wide slot limit bounds claimed and in-flight deliveries
//     across ticks. In-flight goroutines track through d.inflight (sync.WaitGroup).
//     On ctx.Done() the Run loop blocks on d.inflight.Wait() with a
//     10-second deadline (per cmd/schedd/main.go shutdown contract),
//     so SIGTERM never loses an in-flight row.
//
//   - The dispatcher's Sleeper and Now are struct fields. Tests
//     fast-forward 7.5 hours of backoff in <1s by stubbing these;
//     the struct-field location (not package vars) makes concurrent
//     tests safe because each dispatcher instance owns its own
//     clock. Mirrors pkg/webhookdedupe.nowFunc's design intent
//     (sweeper_test.go:36-58).
//
// Queue ordering:
//   - The claim query is bounded to DefaultCap rows per tick and
//     takes one due row per selected account before a second row
//     from any account. The starting account rotates per tick so
//     extra slots are shared across the fleet.
//
// Why exponential backoff with ±25% jitter:
//   - Matches the pkg/webhookout backoff shape (5 attempts,
//     2s/8s/32s/128s ±25%) so the customer-facing retry behaviour is
//     consistent across the alert + webhook surfaces. The webhook
//     dispatcher extends the ladder to 7 attempts (30s/2m/10m/20m/1h/6h
//     on default retry policy) to absorb longer customer outages.
//
// Why DLQ at attempt 7:
//   - Issue #476's acceptance criterion: after 7 attempts the
//     customer endpoint has had 7.5h of patience. The customer can
//     inspect via GET /deliveries and POST /deliveries/{id}/retry to
//     re-arm the budget. No retry after 7 — past 7 the operator
//     should investigate.
package webhook

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/audit"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

// Tunables. The dispatcher claims up to 32 rows per five-second tick,
// permits up to 64 rows to be claimed or in flight across ticks, and
// drains for up to ten seconds on shutdown.
const (
	DefaultTick        = 5 * time.Second
	DefaultCap         = 32
	DefaultMaxInFlight = 64
	DefaultPerAttempt  = 10 * time.Second
	// Receiver-requested delays are honored up to one day. This prevents
	// an endpoint from leaving a retry pending indefinitely.
	maxReceiverRetryAfter = 24 * time.Hour
	// DefaultTimeoutCooldown pauses a subscription whose receiver let an
	// attempt time out (ADR-20261101093517), like a 429/503 Retry-After.
	// Without it a receiver that hangs held every slot it could claim for
	// DefaultPerAttempt each, again on every retry. After the pause one
	// recovery probe runs; a success reopens the subscription, another
	// timeout pauses it again.
	DefaultTimeoutCooldown = time.Minute
	// DefaultDrainTimeout is the budget for in-flight goroutines to
	// finish on ctx.Done(). Matches the cmd/schedd/main.go 10s
	// shutdown pattern; the HTTP graceful stop timeout is 5s and the
	// dispatcher is a sibling goroutine, not an HTTP server, so it
	// gets its own budget.
	DefaultDrainTimeout = 10 * time.Second
)

// defaultBackoff is the retry schedule for retry_policy='default'.
// Uses a "30s, 2m, 10m, 20m, 1h, 6h" ladder — 6 retries
// after the initial attempt = 7 attempts total. Lives as a package-
// level constant (not a struct field) because the schedule is
// read-only after init — schedd runs one Dispatcher per process,
// and tests use the WithBackoffs helper to swap the schedules
// without mutating globals.
var defaultBackoff = []time.Duration{
	30 * time.Second,
	2 * time.Minute,
	10 * time.Minute,
	20 * time.Minute,
	1 * time.Hour,
	6 * time.Hour,
}

// aggressiveBackoff halves each step. Mirrors the alert-side "we
// need this to land fast" shape.
var aggressiveBackoff = []time.Duration{
	15 * time.Second,
	1 * time.Minute,
	5 * time.Minute,
	10 * time.Minute,
	30 * time.Minute,
	3 * time.Hour,
}

// noBackoff is the empty schedule — the dispatcher marks 'dead'
// immediately on any non-2xx response. retry_policy='none' is the
// "I'm just testing this endpoint" toggle.
var noBackoff = []time.Duration{}

// DefaultBackoffs is the read-only schedule map keyed by retry
// policy. Tests and the cmd/schedd production wiring consult this
// table; per-instance overrides go via Dispatcher.WithBackoffs.
var DefaultBackoffs = map[state.AppWebhookRetryPolicy][]time.Duration{
	state.AppWebhookRetryDefault:    defaultBackoff,
	state.AppWebhookRetryAggressive: aggressiveBackoff,
	state.AppWebhookRetryNone:       noBackoff,
}

// ErrDeliveryExhausted is returned by ComputeBackoff when the
// supplied attempt is past the schedule's end. The caller
// (deliverOne) translates this into MarkDead.
var ErrDeliveryExhausted = errors.New("webhook: backoff schedule exhausted")

// ComputeBackoff returns the delay before the (attempt+1)-th try.
// attempt is 0-indexed: 0 → first retry (delay before attempt 2).
// The result carries ±25% jitter so a fleet of retries doesn't
// thundering-herd the customer's endpoint.
//
// Returns ErrDeliveryExhausted when attempt >= len(schedule) — the
// caller marks the row dead.
//
// Jitter source: crypto/rand seeded from the kernel RNG (4 bytes
// scaled into [-0.25, +0.25]). We don't use math/rand because the
// seed-by-time is observable from the customer's monitoring and
// could let an attacker predict the exact retry wave. Backoff is
// not a security primitive but the retry-timing-leak pattern is
// the same one pkg/webhookout avoids at line 308-313.
func ComputeBackoff(schedule []time.Duration, attempt int) (time.Duration, error) {
	if attempt < 0 {
		return 0, fmt.Errorf("webhook: negative attempt %d", attempt)
	}
	if attempt >= len(schedule) {
		return 0, ErrDeliveryExhausted
	}
	base := schedule[attempt]
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// crypto/rand failure is a hard error in FIPS mode but the
		// runtime path stays alive even if jitter falls back to a
		// deterministic offset. We pick +0.0 (no jitter) so the
		// customer at least gets the bare minimum delay. Returning
		// the error here would let the caller MarkDead the row
		// (the scheduleErr branch above DLQs), which is wrong —
		// the row's attempt is recoverable on the next tick.
		//nolint:nilerr  // see comment above
		return base, nil
	}
	u := binary.BigEndian.Uint32(buf[:])
	// Map u in [0, 2^32) into [-0.25, +0.25].
	offset := (float64(u)/float64(1<<32) - 0.5) * 0.5
	return time.Duration(float64(base) * (1.0 + offset)), nil
}

// receiverRetryAfterAt parses the two HTTP Retry-After forms into a retry
// deadline. Invalid or past values leave the policy backoff in control. A
// valid value beyond one day is capped so a receiver cannot indefinitely
// stall a durable delivery. The raw header is never stored or logged.
func receiverRetryAfterAt(header string, now time.Time) (time.Time, bool) {
	if len(header) > 128 {
		return time.Time{}, false
	}
	value := strings.TrimSpace(header)
	if value == "" {
		return time.Time{}, false
	}
	maxAt := now.Add(maxReceiverRetryAfter)
	allDigits := true
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		seconds, err := strconv.ParseUint(value, 10, 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return time.Time{}, false
		}
		if err != nil || seconds > uint64(maxReceiverRetryAfter/time.Second) {
			return maxAt, true
		}
		return now.Add(time.Duration(seconds) * time.Second), true
	}
	at, err := http.ParseTime(value)
	if err != nil || !at.After(now) {
		return time.Time{}, false
	}
	if at.After(maxAt) {
		return maxAt, true
	}
	return at, true
}

// scheduleFor returns the backoff schedule for a retry policy. The
// "none" policy returns an empty schedule so the first non-2xx
// response marks the row dead. Per-instance overrides installed via
// Dispatcher.WithBackoffs take precedence over DefaultBackoffs so
// tests can pin the schedule deterministically.
func (d *Dispatcher) scheduleFor(p state.AppWebhookRetryPolicy) []time.Duration {
	if d.Backoffs != nil {
		if s, ok := d.Backoffs[p]; ok {
			return s
		}
	}
	if s, ok := DefaultBackoffs[p]; ok {
		return s
	}
	return defaultBackoff
}

// Dispatcher is the cmd/schedd-side webhook queue drain. One
// Dispatcher per schedd process; the store + pool + auditor are
// shared with the cron loop and invocation drain.
type Dispatcher struct {
	store   state.Store
	auditor *audit.Auditor
	log     *slog.Logger

	// IdentityLoader returns the age X25519 identities the dispatcher
	// uses to open sealed webhook secrets. Mirrors pkg/alerts/evaluator.go
	// identity loader contract (lines 380-395). Returning nil is the
	// canonical "no identity available" mode (FAAS_HOST_AGE_IDENTITY_PATH
	// unset); the dispatcher skips the row rather than dispatching with
	// a half-built envelope.
	IdentityLoader func() []*agekey.Identity

	// Sleeper and Now are clock-injection seams for tests. Default
	// values are time.Sleep and time.Now. Tests fast-forward 7.5h
	// of backoff in <1s by overriding these on the struct.
	Sleeper func(time.Duration)
	Now     func() time.Time

	// Tick is the per-cycle wait. Default 5s.
	Tick time.Duration

	// Cap is the per-tick claim limit. Default 32.
	Cap int

	// maxInFlight bounds delivery work across ticks. Set before Run.
	maxInFlight int
	loadMu      sync.Mutex
	reserved    int
	active      int
	// backlog records that the last claim found due deliveries, so more
	// may be waiting; guarded by loadMu. While it holds, each finished
	// delivery signals wake and Run claims again at once instead of at the
	// next Tick, so a backlog drains at delivery speed rather than at one
	// Cap-sized batch per Tick. wake is created by Run and holds at most
	// one pending signal.
	backlog bool
	wake    chan struct{}

	// Backoffs overrides the per-retry-policy schedule. When nil,
	// the dispatcher consults DefaultBackoffs. Tests install
	// short schedules here so a 7-attempt path runs in <1s wall.
	Backoffs map[state.AppWebhookRetryPolicy][]time.Duration

	// HTTPClient overrides the delivery client (tests). Production
	// leaves it nil: every delivery then sends through
	// webhookout.SharedHTTPClient, the process-wide SSRF-guarded client
	// with a bounded idle pool, with PerAttempt as its timeout. One
	// pool for the process is the point: a client per delivery left a
	// keep-alive connection idling per delivery. The e2e sets
	// FAAS_EGRESS_ALLOW_LOOPBACK=1 to permit loopback.
	HTTPClient    *http.Client
	HealthMetrics *DeliveryHealthMetrics

	// PerAttempt is the per-attempt HTTP timeout. Default 10s.
	PerAttempt time.Duration

	// inflight tracks goroutines spawned by tick(). On ctx.Done()
	// the Run loop waits for these to drain.
	inflight sync.WaitGroup
}

// NewDispatcher constructs a Dispatcher with all defaults applied.
// The caller still wires store + auditor + log via the With*
// setters (functional-options pattern, mirrors sched.NewDrain).
func NewDispatcher(store state.Store, aud *audit.Auditor, log *slog.Logger) *Dispatcher {
	return &Dispatcher{
		store:       store,
		auditor:     aud,
		log:         log,
		Sleeper:     time.Sleep,
		Now:         time.Now,
		Tick:        DefaultTick,
		Cap:         DefaultCap,
		maxInFlight: DefaultMaxInFlight,
		PerAttempt:  DefaultPerAttempt,
		HTTPClient:  nil,
		Backoffs:    nil, // nil → consult DefaultBackoffs
	}
}

// WithTick overrides the per-tick wait (tests).
func (d *Dispatcher) WithTick(t time.Duration) *Dispatcher {
	d.Tick = t
	return d
}

// WithCap overrides the per-tick claim limit (tests).
func (d *Dispatcher) WithCap(c int) *Dispatcher {
	d.Cap = c
	return d
}

// WithMaxInFlight sets the process-wide capacity before Run starts.
func (d *Dispatcher) WithMaxInFlight(n int) *Dispatcher {
	if n > 0 {
		d.maxInFlight = n
	}
	return d
}

// WithBackoffs overrides the per-retry-policy schedule. Each entry
// in `b` replaces the corresponding DefaultBackoffs entry; absent
// keys fall back to DefaultBackoffs. Tests use this to pin a
// short schedule so the 7-attempt DLQ path runs in <1s.
func (d *Dispatcher) WithBackoffs(b map[state.AppWebhookRetryPolicy][]time.Duration) *Dispatcher {
	merged := make(map[state.AppWebhookRetryPolicy][]time.Duration, len(DefaultBackoffs)+len(b))
	for k, v := range DefaultBackoffs {
		merged[k] = v
	}
	for k, v := range b {
		merged[k] = v
	}
	d.Backoffs = merged
	return d
}

// Run blocks until ctx is cancelled, then drains in-flight
// goroutines up to DefaultDrainTimeout. Mirrors pkg/sched/drain.go
// Run's "ctx.Done() returns nil" contract: a cancelled context is a
// clean exit, not an error.
func (d *Dispatcher) Run(ctx context.Context) error {
	d.loadMu.Lock()
	d.wake = make(chan struct{}, 1)
	d.loadMu.Unlock()
	ticker := time.NewTicker(d.Tick)
	defer ticker.Stop()
	var healthTicker *time.Ticker
	var healthC <-chan time.Time
	if d.HealthMetrics != nil {
		d.refreshHealth(ctx)
		healthTicker = time.NewTicker(time.Minute)
		healthC = healthTicker.C
		defer healthTicker.Stop()
	}

	for {
		select {
		case <-ctx.Done():
			return d.shutdown()
		case <-healthC:
			d.refreshHealth(ctx)
		case <-ticker.C:
			d.cycle(ctx)
		case <-d.wake:
			// Backlog re-claims skip the tick's relay drains; they stay
			// on the Tick cadence.
			d.claim(ctx)
		}
	}
}

func (d *Dispatcher) refreshHealth(ctx context.Context) {
	now := d.Now()
	health, err := d.store.AppWebhookFleetQueueHealth(ctx, now)
	if err != nil {
		d.HealthMetrics.markPollFailed()
		d.log.Warn("webhook: delivery health poll", "err", err)
	} else {
		d.HealthMetrics.setFleetQueueHealth(now, health)
	}
	transitions, ok := d.store.(state.AppLifecycleTransitionHealthStore)
	if !ok {
		d.HealthMetrics.markLifecycleTransitionPollFailed()
	} else if transitionHealth, err := transitions.AppLifecycleTransitionHealth(ctx); err != nil {
		d.HealthMetrics.markLifecycleTransitionPollFailed()
		d.log.Warn("webhook: app lifecycle transition health poll", "err", err)
	} else {
		d.HealthMetrics.setLifecycleTransitionHealth(now, transitionHealth)
	}
	outbox, ok := d.store.(state.AppWebhookEventOutboxHealthStore)
	if !ok {
		d.HealthMetrics.markEventOutboxPollFailed()
	} else if outboxHealth, err := outbox.AppWebhookEventOutboxHealth(ctx); err != nil {
		d.HealthMetrics.markEventOutboxPollFailed()
		d.log.Warn("webhook: event outbox health poll", "err", err)
	} else {
		d.HealthMetrics.setEventOutboxHealth(now, outboxHealth)
	}
}

// shutdown blocks until in-flight goroutines finish or the 10s
// deadline hits. The deadline is a backstop — the inflight wait is
// bounded by PerAttempt + a single backoff schedule slot, both
// individually < 7.5h but the customer-driven wait may be large in
// practice.
func (d *Dispatcher) shutdown() error {
	done := make(chan struct{})
	go func() { d.inflight.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-time.After(DefaultDrainTimeout):
		d.log.Warn("webhook: drain deadline hit; some in-flight rows may be re-claimed on next boot")
		return nil
	}
}

// cycle is the per-tick drain walk. Private — public tests drive it
// via Dispatcher.Run with a stubbed ticker.
func (d *Dispatcher) cycle(ctx context.Context) {
	parkRelayOK := true
	if parks, ok := d.store.(state.AppParkTransitionStore); ok {
		if _, err := parks.DrainDrainedAppParkTransitions(ctx, 16); err != nil {
			parkRelayOK = false
			d.log.Warn("webhook: reconcile drained app parks", "err", err)
		}
	}
	wakeRelayOK := true
	if wakes, ok := d.store.(state.AppWakeTransitionStore); ok {
		if _, err := wakes.DrainReadyAppWakeTransitions(ctx, 16); err != nil {
			wakeRelayOK = false
			d.log.Warn("webhook: reconcile ready app wakes", "err", err)
		}
	}
	if outbox, ok := d.store.(state.AppWebhookEventOutboxStore); ok {
		if _, err := outbox.DrainAppWebhookEventOutbox(ctx, 16); err != nil {
			d.HealthMetrics.setOutboxRelaySuccess(false)
			d.log.Warn("webhook: event outbox relay", "err", err)
		} else {
			d.HealthMetrics.setOutboxRelaySuccess(parkRelayOK && wakeRelayOK)
		}
	}
	d.claim(ctx)
}

// claim reserves dispatch capacity, claims due deliveries and starts them.
// Finding any due rows marks a backlog (see Dispatcher.backlog). A failed
// claim clears it, and so does an empty one with no delivery running (see
// settleBacklog), so the Tick drives the next attempt. When no
// capacity is free the backlog flag is left as is: a finishing delivery
// frees a slot and wakes the next claim.
func (d *Dispatcher) claim(ctx context.Context) {
	limit := d.reserveClaimSlots()
	if limit == 0 {
		return
	}
	now := d.Now()
	claimed, err := d.store.ClaimDueAppWebhookDeliveries(ctx, limit, now)
	if err != nil {
		d.finishClaim(limit, 0)
		d.setBacklog(false)
		d.log.Warn("webhook: claim", "err", err)
		return
	}
	if len(claimed) > limit {
		d.finishClaim(limit, 0)
		d.setBacklog(false)
		d.log.Error("webhook: claim returned more rows than requested", "limit", limit, "returned", len(claimed))
		return
	}
	d.inflight.Add(len(claimed))
	d.finishClaim(limit, len(claimed))
	d.settleBacklog(len(claimed))
	for _, row := range claimed {
		// Capture the loop variable — Go 1.22+ per-loop semantics
		// make this explicit; we do it the explicit way for
		// readability across Go versions.
		row := row
		go func() {
			defer d.inflight.Done()
			defer d.finishDelivery()
			d.deliverOne(ctx, row)
		}()
	}
}

func (d *Dispatcher) reserveClaimSlots() int {
	d.loadMu.Lock()
	defer d.loadMu.Unlock()
	limit := min(d.Cap, d.maxInFlight-d.reserved-d.active)
	if limit < 0 {
		limit = 0
	}
	d.reserved += limit
	d.HealthMetrics.setDispatchLoad(d.active, d.reserved+d.active, d.maxInFlight)
	return limit
}

func (d *Dispatcher) finishClaim(reserved, claimed int) {
	d.loadMu.Lock()
	defer d.loadMu.Unlock()
	d.reserved -= reserved
	d.active += claimed
	d.HealthMetrics.setDispatchLoad(d.active, d.reserved+d.active, d.maxInFlight)
}

func (d *Dispatcher) finishDelivery() {
	d.loadMu.Lock()
	defer d.loadMu.Unlock()
	d.active--
	d.HealthMetrics.setDispatchLoad(d.active, d.reserved+d.active, d.maxInFlight)
	if d.backlog && d.wake != nil {
		select {
		case d.wake <- struct{}{}:
		default:
		}
	}
}

// settleBacklog records what a successful claim found. Rows mean a backlog.
// An empty claim during a backlog does not always mean the backlog is gone:
// the account and subscription in-flight caps (ADR-20261101093517) hold due
// rows back while this dispatcher's own deliveries fill them. Clearing the
// flag then left those rows to the next Tick, five seconds per cap's worth,
// and one account's backlog drained at 18 deliveries/s instead of 120. So
// the flag stays while deliveries are in flight, whose completions free the
// caps and claim again, and clears once an empty claim finds none running.
// That costs at most one empty claim per running delivery, and wakes
// coalesce.
func (d *Dispatcher) settleBacklog(claimed int) {
	d.loadMu.Lock()
	defer d.loadMu.Unlock()
	d.backlog = claimed > 0 || (d.backlog && d.active > 0)
}

func (d *Dispatcher) setBacklog(backlog bool) {
	d.loadMu.Lock()
	defer d.loadMu.Unlock()
	d.backlog = backlog
}

// deliverOne POSTs one row through pkg/webhookout.Dispatcher, then
// stamps the result via the appropriate Mark* method. Always
// returns — the run loop does not abort on individual delivery
// failures.
func (d *Dispatcher) deliverOne(ctx context.Context, row state.AppWebhookDelivery) {
	blocked, err := d.store.ScenarioWebhookDeliveryBlocked(ctx, row.AppID, row.WebhookID)
	if err != nil {
		d.log.WarnContext(ctx, "webhook: rehearsal policy check failed", "delivery_id", row.ID)
		return // Unknown authority never permits transmission; the lease can retry.
	}
	if blocked {
		d.markDead(ctx, row, state.ScenarioWebhookSuppressed)
		return
	}
	// Load the subscription row so we know the target_url + secret +
	// retry_policy. The store guarantees the webhook row exists
	// (FK CASCADE on the delivery ledger would have prevented the
	// delivery from being created if not).
	hook, err := d.store.AppWebhookByID(ctx, row.WebhookID)
	if err != nil {
		// The subscription was deleted between RecordDelivery and
		// the dispatcher claim — FK CASCADE should have wiped the
		// delivery row too, so this branch is unreachable in
		// practice. Mark dead defensively so the row doesn't leak.
		d.markDead(ctx, row, fmt.Sprintf("webhook: subscription %s missing: %v", row.WebhookID, err))
		return
	}
	if !hook.Enabled {
		// The customer disabled the subscription while a delivery
		// was in flight. Park the row in dead with a "disabled"
		// reason so the operator can grep for it.
		d.markDead(ctx, row, "webhook: subscription disabled")
		return
	}
	receiver, receiverErr := d.sandboxReceiver(ctx, hook, row)
	if receiverErr != nil {
		if errors.Is(receiverErr, state.ErrNotFound) {
			d.markDead(ctx, row, "webhook: sandbox receiver no longer owns this delivery")
		} else {
			d.log.WarnContext(ctx, "webhook: sandbox receiver authority unavailable", "delivery_id", row.ID)
		}
		return
	}
	if row.Event == state.AppWebhookEventRecoveryReviewReady {
		guard, ok := d.store.(state.WorkflowRecoveryReviewNotificationStore)
		if !ok {
			d.log.WarnContext(ctx, "webhook: recovery review guard unavailable", "delivery_id", row.ID)
			return
		}
		allowed, reason, err := guard.WorkflowRecoveryReviewNotificationAllowed(ctx, row, d.Now())
		if err != nil {
			d.log.WarnContext(ctx, "webhook: recovery review check failed", "delivery_id", row.ID)
			return
		}
		if !allowed {
			d.markDead(ctx, row, "webhook: recovery review notification suppressed: "+reason)
			return
		}
	}
	if row.Event == state.AppWebhookEventRecoveryReviewFinished {
		guard, ok := d.store.(state.WorkflowRecoveryReviewCompletionNotificationStore)
		if !ok {
			d.log.WarnContext(ctx, "webhook: review completion guard unavailable", "delivery_id", row.ID)
			return
		}
		allowed, reason, err := guard.WorkflowRecoveryReviewCompletionNotificationAllowed(ctx, row)
		if err != nil {
			d.log.WarnContext(ctx, "webhook: review completion check failed", "delivery_id", row.ID)
			return
		}
		if !allowed {
			d.markDead(ctx, row, "webhook: review completion suppressed: "+reason)
			return
		}
	}
	if row.Event == state.OperationEffectEvent {
		guard, ok := d.store.(state.OperationEffectDeliveryStore)
		if !ok {
			d.markDead(ctx, row, "webhook: operation effect scope guard unavailable")
			return
		}
		allowed, err := guard.OperationEffectDeliveryAllowed(ctx, row.ID)
		if errors.Is(err, state.ErrNotOperationEffect) {
			// Preserve arbitrary event names in the existing application outbox.
			allowed, err = true, nil
		}
		if err != nil {
			// Do not consume authority or transmit while its state is unknown.
			// The existing in-flight lease will recover the delivery for retry.
			d.log.WarnContext(ctx, "webhook: operation effect scope check failed", "delivery_id", row.ID)
			return
		}
		if !allowed {
			d.markDead(ctx, row, "webhook: operation effect scope or destination revoked")
			return
		}
	}
	if row.Event == state.AppWebhookEventPostgresBackupFirstRun || row.Event == state.AppWebhookEventPostgresBackupFirstRunOverdue ||
		row.Event == state.AppWebhookEventPostgresBackupScheduleRecovery {
		guard, ok := d.store.(state.ProjectBackupScheduleFirstRunWebhookDeliveryGuard)
		if !ok {
			d.markDead(ctx, row, "webhook: backup schedule scope guard unavailable")
			return
		}
		allowed, err := guard.ProjectBackupScheduleFirstRunWebhookDeliveryAllowed(ctx, row, hook)
		if err != nil {
			d.log.WarnContext(ctx, "webhook: backup schedule scope check failed", "delivery_id", row.ID)
			return
		}
		if !allowed {
			d.markDead(ctx, row, "webhook: backup schedule receiver revoked or changed")
			return
		}
	}

	if row.Event == state.AppWebhookEventPostgresPromotionQueryRegression {
		guard, ok := d.store.(state.PostgresPromotionQueryAlertDeliveryGuard)
		if !ok {
			d.markDead(ctx, row, "webhook: promotion regression scope guard unavailable")
			return
		}
		allowed, err := guard.PostgresPromotionQueryAlertDeliveryAllowed(ctx, row, hook)
		if err != nil {
			d.log.WarnContext(ctx, "webhook: promotion regression scope check failed", "delivery_id", row.ID)
			return
		}
		if !allowed {
			d.markDead(ctx, row, "webhook: promotion regression receiver revoked or changed")
			return
		}
	}

	// Unseal the secret. apid sealed on write; we unseal on
	// dispatch. Mirrors the alert dispatcher's flow
	// (pkg/alerts/evaluator.go:404-426): secretbox.OpenBytesMulti
	// with the loaded identity. The secret NEVER lands in a log
	// line — only the namespace mismatch / open error is reported.
	//
	// Webhook secrets use secretbox.SealBytes (the blob-with-
	// namespace variant) NOT SealOne (the env-var Envelope variant).
	// The seal/unseal shape matches the alert-secret path so a
	// single host.age identity covers both surfaces.
	openIdents := d.IdentityLoader()
	if len(openIdents) == 0 {
		// No identity available → DLQ. Retrying with the same broken
		// state machine would just cycle the row through 7 attempts
		// before the operator notices; the operator must rotate
		// host.age first (then run `webhooks retry`). Mirrors the
		// pkg/alerts/evaluator.go:404-426 short-circuit.
		d.log.Warn("webhook: identity loader returned nil; marking dead",
			"webhook_id", hook.ID, "delivery_id", row.ID)
		if d.markDead(ctx, row, "webhook: no age identity available") {
			d.emitAudit(ctx, "webhook.dead", row, hook,
				fmt.Errorf("no age identity available"), 0)
		}
		return
	}
	ns, plaintext, err := secretbox.OpenBytesMulti(openIdents, hook.SecretSealed)
	if err != nil {
		d.markDead(ctx, row, fmt.Sprintf("webhook: unseal secret: %v", err))
		return
	}
	if ns != api.AppWebhookSecretNamespace {
		d.markDead(ctx, row, fmt.Sprintf("webhook: namespace mismatch: got=%s want=%s", ns, api.AppWebhookSecretNamespace))
		return
	}
	secret := plaintext

	// Build the wire body. The dispatcher's external contract is
	// the Event shape pkg/webhookout expects:
	//   {id, occurred_at, rule, rule_name, app_id, payload}
	// We fill rule='app.webhook' (the surface name), rule_name=event
	// (so dashboards key off the event), and the rest verbatim.
	source := "urn:gregale:app:" + row.AppID
	subject := "apps/" + row.AppID
	if hook.Scope == state.AppWebhookScopePlatformTenant {
		source = "urn:gregale:platform-tenant:" + hook.PlatformTenantID
		subject = "platform-tenants/" + hook.PlatformTenantID
	} else if hook.Scope == state.AppWebhookScopeAccount && row.AppID == "" {
		source = "urn:gregale:account:" + row.AccountID
		subject = "accounts/" + row.AccountID
	}
	evt := webhookout.Event{
		ID:         row.ID,
		OccurredAt: row.CreatedAt,
		Rule:       "app.webhook",
		RuleName:   string(row.Event),
		AppID:      row.AppID,
		Source:     source,
		Type:       string(row.Event),
		Subject:    subject,
		AccountID:  row.AccountID,
		Data:       json.RawMessage(row.Payload),
		Payload: map[string]any{
			"event":       string(row.Event),
			"webhook_id":  row.WebhookID,
			"delivery_id": row.ID,
			"attempt":     row.Attempt,
			"data":        json.RawMessage(row.Payload),
		},
	}

	// ADR-752: a datadog webhook sends its secret as a Datadog API key, so
	// it must only ever reach a Datadog Events API endpoint. apid enforces
	// this on write; re-check here so a stored row cannot redirect the key.
	if hook.DeliveryFormat == state.AppWebhookDeliveryFormat(webhookout.DeliveryFormatDatadog) {
		if !api.IsDatadogEventsURL(hook.TargetURL) {
			d.markDead(ctx, row, "webhook: datadog delivery target is not a Datadog Events API endpoint")
			return
		}
		if app, appErr := d.store.AppByID(ctx, row.AppID); appErr == nil {
			evt.Service = app.Slug
		}
	}

	// Per-delivery dispatcher. We construct one per call so the
	// HeaderSet is locked in (issue #476's wire is HeaderSetWebhook)
	// and the Sleeper is the dispatcher-level injection (tests
	// fast-forward 7.5h of backoff in <1s). It is cheap: with a nil
	// HTTPClient it sends through the process-wide shared client, so
	// constructing one per delivery opens no transport of its own.
	signer := webhookout.NewSigner(secret)
	client, target := d.HTTPClient, hook.TargetURL
	if receiver != nil {
		if receiver.partnerTarget != "" {
			target = receiver.partnerTarget
			if client == nil {
				guarded := *webhookout.GuardedHTTPClient()
				guarded.Timeout = d.PerAttempt
				client = &guarded
			}
		} else {
			receiver.signer = signer
			client = &http.Client{Transport: receiver}
		}
	}
	disp := webhookout.NewDispatcher(webhookout.DispatcherOptions{
		MaxAttempts: 1, // the dispatcher owns the retry ladder
		// The ledger attempt numbers the request: X-Faas-Webhook-Attempt
		// read 1 on every retry (production-us hunt #9).
		FirstAttempt: row.Attempt + 1,
		BaseBackoff:  0,
		PerAttempt:   d.PerAttempt,
		HTTPClient:   client,
		Sleeper:      d.Sleeper,
		Logger:       d.log,
		HeaderSet:    webhookout.HeaderSetWebhook,
		Format:       webhookout.DeliveryFormat(hook.DeliveryFormat),
	})
	startedAt := d.Now()
	res := disp.Dispatch(ctx, webhookout.Target{
		URL:            target,
		Signer:         signer,
		PreviousSigner: d.previousSigner(ctx, hook, openIdents, startedAt),
	}, evt)
	if receiver != nil && receiver.partnerTarget != "" && row.Attempt == 0 && res.Err == nil {
		// Preserve the real HTTP response in the ledger and let the ordinary
		// retry policy redeliver this same delivery ID.
		res.Err = errors.New(api.APISandboxLostAcknowledgement)
	}

	now := d.Now()
	meta := attemptMetadata(ctx, hook, res, startedAt, now)
	if res.Err == nil {
		if err := d.store.MarkAppWebhookDeliverySucceeded(ctx, row.ID, res.StatusCode, row.Attempt, row.NextAttemptAt, now, meta); d.markRecorded(row, err) {
			d.emitAudit(ctx, "webhook.delivered", row, hook, nil, res.StatusCode)
		}
		return
	}
	if errors.Is(res.Err, webhookout.ErrTerminal) ||
		errors.Is(res.Err, oci.ErrImageEgressDenied) {
		if d.markDead(ctx, row, fmt.Sprintf("webhook: terminal delivery error: %v", res.Err), meta) {
			d.emitAudit(ctx, "webhook.dead", row, hook, res.Err, res.StatusCode)
		}
		return
	}

	// Failure path. Decide retry vs DLQ via the retry-policy
	// schedule + the row's current attempt count.
	schedule := d.scheduleFor(hook.RetryPolicy)
	if len(schedule) == 0 {
		// retry_policy='none' — first failure is terminal.
		if d.markDead(ctx, row, fmt.Sprintf("webhook: %v (retry_policy=none)", res.Err), meta) {
			d.emitAudit(ctx, "webhook.dead", row, hook, res.Err, res.StatusCode)
		}
		return
	}
	delay, scheduleErr := ComputeBackoff(schedule, row.Attempt)
	if scheduleErr != nil {
		// Past the schedule → DLQ.
		if d.markDead(ctx, row, fmt.Sprintf("webhook: %v (budget exhausted at attempt=%d)", res.Err, row.Attempt+1), meta) {
			d.emitAudit(ctx, "webhook.dead", row, hook, res.Err, res.StatusCode)
		}
		return
	}
	// A receiver may ask us to slow down on 429/503. Keep the policy
	// backoff as the minimum, so a short or invalid header cannot make
	// retries more aggressive. The parsed deadline is capped at 24h.
	nextAttemptAt := now.Add(delay)
	if meta.ReceiverCooldownUntil != nil && meta.ReceiverCooldownUntil.After(nextAttemptAt) {
		nextAttemptAt = *meta.ReceiverCooldownUntil
	}
	// Mark 'failed' with the chosen next attempt deadline.
	// The claim query's WHERE next_attempt_at <= now predicate picks
	// it up when the time arrives.
	if err := d.store.MarkAppWebhookDeliveryFailed(ctx, row.ID, res.StatusCode, row.Attempt,
		row.NextAttemptAt, fmt.Sprintf("webhook: %v", singleAttemptError(res.Err)), nextAttemptAt, meta); d.markRecorded(row, err) {
		d.emitAudit(ctx, "webhook.failed", row, hook, res.Err, res.StatusCode)
	}
}

// previousSigner returns a signer for the secret a rotation replaced while
// its overlap window lasts (ADR-20261101093517), or nil. A store without the
// lookup, a failed read or a secret that does not open sends the current
// signature alone: the overlap helps receivers switch secrets and is never a
// reason to hold a delivery. Datadog deliveries carry an API key, not a
// signature, so they skip the lookup.
func (d *Dispatcher) previousSigner(ctx context.Context, hook state.AppWebhook, idents []*agekey.Identity, now time.Time) *webhookout.Signer {
	store, ok := d.store.(state.AppWebhookPreviousSecretStore)
	if !ok || hook.DeliveryFormat == state.AppWebhookDeliveryFormat(webhookout.DeliveryFormatDatadog) {
		return nil
	}
	sealed, err := store.PreviousAppWebhookSecret(ctx, hook.ID, now)
	if err != nil {
		d.log.WarnContext(ctx, "webhook: previous secret lookup failed", "webhook_id", hook.ID, "err", err)
		return nil
	}
	if len(sealed) == 0 {
		return nil
	}
	ns, plaintext, err := secretbox.OpenBytesMulti(idents, sealed)
	if err != nil || ns != api.AppWebhookSecretNamespace || len(plaintext) == 0 {
		d.log.WarnContext(ctx, "webhook: previous secret did not open; signing with the current secret only", "webhook_id", hook.ID)
		return nil
	}
	return webhookout.NewSigner(plaintext)
}

// attemptMetadata records an attempt's interval and the receiver
// backpressure it showed: a 429/503 Retry-After deadline, or, for an attempt
// that timed out, DefaultTimeoutCooldown (ADR-20261101093517). The store
// applies the cooldown to the subscription, so one slow receiver holds at
// most one recovery probe instead of its whole per-subscription share of
// the delivery pool for a full timeout each.
func attemptMetadata(ctx context.Context, hook state.AppWebhook, res webhookout.Result, startedAt, now time.Time) state.AppWebhookAttemptMetadata {
	meta := state.AppWebhookAttemptMetadata{StartedAt: startedAt, FinishedAt: now, ResponseCode: res.StatusCode}
	var until time.Time
	ok := false
	switch {
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable:
		until, ok = receiverRetryAfterAt(res.RetryAfter, now)
	case ctx.Err() == nil && isAttemptTimeout(res.Err):
		until, ok = now.Add(DefaultTimeoutCooldown), true
	}
	if ok && until.After(now) {
		meta.ReceiverCooldownUntil = &until
		meta.ReceiverCooldownTargetURL = hook.TargetURL
	}
	return meta
}

// isAttemptTimeout reports whether an attempt ran out of its PerAttempt
// budget (the client timeout) rather than failing outright.
func isAttemptTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// singleAttemptError drops webhookout's retry-budget wrapper. This dispatcher
// sends one request per call and owns the retry ladder, so "retryable
// failure after MaxAttempts" misdescribed a delivery still scheduled to
// retry; the receiver's own failure is what the ledger should show.
func singleAttemptError(err error) error {
	if !errors.Is(err, webhookout.ErrAttemptsExhausted) {
		return err
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, inner := range joined.Unwrap() {
			if !errors.Is(inner, webhookout.ErrAttemptsExhausted) {
				return inner
			}
		}
	}
	return err
}

func (d *Dispatcher) markDead(ctx context.Context, row state.AppWebhookDelivery, reason string, meta ...state.AppWebhookAttemptMetadata) bool {
	if !d.markRecorded(row, d.store.MarkAppWebhookDeliveryDead(ctx, row.ID, row.Attempt, row.NextAttemptAt, reason, meta...)) {
		return false
	}
	d.HealthMetrics.markDead()
	return true
}

func (d *Dispatcher) markRecorded(row state.AppWebhookDelivery, err error) bool {
	if err == nil {
		return true
	}
	d.log.Warn("webhook: attempt outcome not recorded", "delivery_id", row.ID,
		"attempt", row.Attempt+1, "err", err)
	return false
}

// emitAudit writes the audit row. Best-effort: a failed audit emission
// must not abort the delivery cycle (mirrors pkg/sched/loop.go:1498-1563).
// accountID is supplied as a pointer per audit.Auditor.Emit's contract
// (pkg/audit/audit.go:104); the row's account_id is required, so we
// dereference a local copy rather than passing nil.
//
// Nil auditor is allowed: tests that don't care about audit emit
// (e.g. backoff math + claim ordering) skip the row rather than
// panic. The cmd/schedd production wiring always supplies one.
func (d *Dispatcher) emitAudit(ctx context.Context, kind string, row state.AppWebhookDelivery, hook state.AppWebhook, deliveryErr error, statusCode int) {
	if d.auditor == nil {
		return
	}
	accountID := row.AccountID
	subject := row.WebhookID
	details := map[string]any{
		"delivery_id":  row.ID,
		"webhook_id":   row.WebhookID,
		"app_id":       row.AppID,
		"account_id":   row.AccountID,
		"event":        string(row.Event),
		"target_url":   api.RedactURLUserinfo(hook.TargetURL),
		"attempt":      row.Attempt,
		"status_code":  statusCode,
		"retry_policy": string(hook.RetryPolicy),
		"subject":      subject,
	}
	if deliveryErr != nil {
		details["err"] = deliveryErr.Error()
	}
	d.auditor.Emit(ctx, kind, &accountID, details)
}
