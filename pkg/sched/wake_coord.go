package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Wake coordinator (ADR-098): per-app, demand-aware coordination for the wake
// hot path.
//
// This is the schedd-side mirror of pkg/gateway/gate.go (the per-process
// gateway wake gate). The gateway gate only coalesces requests landing on
// one gatewayd-internal process; cron, floor, scaleup, and targets each
// call into schedd independently and bypassed the gate. Hoisting the
// per-app "wake in progress" state onto the Engine coalesces all five wake
// producers within the capacity that live and starting instances can serve.
// A cold burst may start additional wakes when that capacity is exhausted.
//
// Lock discipline (load-bearing — see ADR-098 §Decision):
//
//	wakeCoord.mu is a LEAF lock. It is acquired and released BEFORE
//	e.lockApp(appID) is touched. The reverse order risks permanent
//	deadlock: a pg-notify-driven Forget (C6) takes only wakeCoord.mu
//	while a leader may hold appMu. If the leader ever took wakeCoord.mu
//	under appMu, the Forget goroutine would block forever waiting for
//	appMu and the wake-coord entry would never be evicted.
//
// Phase-1..4 appMu (engine.go:911-1924) is not widened, narrowed, or
// re-entered by this code. The coordinator lives at the boundary, not
// inside the boot.
//
// Detached-ctx contract: the leader's ensure runs on
// context.WithoutCancel(caller) bounded by Engine.wakeLeaderBudget — the TTL
// (default 30 s, WakeQueueTTLSeconds) or, when longer, the boot it starts —
// so a cancelled triggering request cannot kill an in-flight boot that other
// follow-on callers still depend on while request correlation values remain
// available to the boot pipeline.
//
// Error semantics:
//   - ErrQueueFull: every usable wake has reached its follower cap; leaders are
//     unaffected.
//   - ErrAppDeleted: the app was deleted while we were waiting; Forget()
//     closed done with this value so followers unwind promptly.
//   - ctx.Err(): the caller's ctx was cancelled before the leader finished.
//   - nil: the wake succeeded; Outcome.Instance points at the running row.

const (
	// WakeCapDefault mirrors pkg/api/limits.go WakeQueueCap = 512. The
	// Engine-level per-wake cap is intentionally more generous than the
	// gateway's per-process gate because the coordinator is shared across
	// every wake producer on the box. We do not raise the gateway cap here;
	// the gateway remains a pre-filter (a cache in front of the authority).
	wakeCoordCap = 512

	// WakeCoordTTLDefault mirrors pkg/api/limits.go WakeQueueTTLSeconds = 30.
	// The leader's detached ensure goroutine is bounded by this or by
	// wakeLeaderBudget when the boot needs longer; the follower's await uses
	// its own ctx.
	wakeCoordTTLDefault = 30 * time.Second

	// wakeLeaderAdmissionAllowance is the leader's time for admission,
	// layer verification and failover refusals before the boot budget
	// starts.
	wakeLeaderAdmissionAllowance = 10 * time.Second

	// DefaultWakeLeaderBudget is wakeLeaderBudget with the default boot
	// budgets, including the longest startup window a plan allows
	// (ADR-20261114120000). The gateway holds its own wake generation at
	// least this long, so it never gives up on a wake schedd may still
	// finish. Each boot stays bounded by its own app's budget
	// (budgetForWake); this only bounds the detached leader.
	DefaultWakeLeaderBudget = ColdBootTimeout + maxStartupExtension + wakeLeaderAdmissionAllowance
)

// wakeLeaderBudget bounds a coordinated wake's detached leader. The queue
// TTL is the gateway's request hold, not the boot's: a snapshot wake may
// spend the cold-boot budget after a refused restore (ADR-640) and failover
// may place another attempt (ADR-20261022184531), both after admission. A
// leader cut at the TTL cancelled those boots before the engine deadline or
// the watchdog would, and the next request started over from nothing.
func (e *Engine) wakeLeaderBudget() time.Duration {
	if e.bootBudget != nil {
		// Deadline tests shorten the boot budgets; keep the leader in step.
		return max(e.wakeCoord.TTL(), e.budgetFor(state.StateColdBooting)+wakeLeaderAdmissionAllowance)
	}
	return max(e.wakeCoord.TTL(), DefaultWakeLeaderBudget)
}

// ErrQueueFull is returned when every usable wake has reached its follower cap.
// Callers must convert this to a 503/ResourceExhausted response.
var ErrQueueFull = errors.New("sched: wake coordinator queue full")

// ErrAppDeleted is returned when an app is deleted while a wake is in
// flight. The Forget route (C6) closes done with this value so the
// leader's followers unwind without waiting for the TTL.
var ErrAppDeleted = errors.New("sched: app deleted")

// ErrAtCapacity is a typed sentinel the leader's EnsureWake path
// returns when Wake() reports {AtCapacity: true} — the app is at
// max_concurrency (issue #168), so no instance was created. The
// gateway uses this to distinguish "wake hit ceiling, retry against
// existing live targets" from a real admit failure. ADR-098 C11
// review fix: previously the leader set out.Instance =
// &CoordInstance{} (empty fields) which the gRPC server happily
// forwarded as a 200 with zero-valued Instance.
var ErrAtCapacity = errors.New("sched: at capacity")

// ErrNoRequestListener is the at-capacity refusal of a worker or job app: it
// has no request listener, so no request can start it. It wraps ErrAtCapacity.
// Without it the refusal crossed gRPC as "500 schedd operation failed" and a
// visitor of a worker's URL got that after ~5 s on every request
// (production-us hunt #9, H9-169).
var ErrNoRequestListener = fmt.Errorf("%w: the app runs as a background worker or job and has no request listener", ErrAtCapacity)

// CoordOutcome is the result of a coordinated wake. On success
// Instance is non-nil and Err is nil. On failure Instance is nil and Err
// is one of ErrQueueFull / ErrAppDeleted / ctx.Err() / the leader's
// ensure error.
type CoordOutcome struct {
	// Instance is the live row schedd admitted (or the existing
	// RUNNING row the fast-path returned). Nil on the error path.
	Instance *CoordInstance
	// Additional contains other ready instances from the same approved burst.
	// The slice and its entries are immutable once shared with followers.
	Additional []*CoordInstance
	// Err mirrors the leader's outcome. Followers inherit the leader's
	// error verbatim.
	Err error
}

// CoordInstance is the schedd-side projection of the running row that
// wake_coord.go needs to share with followers. We avoid importing the
// engine's full WakeResult here — that would create a cycle. The Engine
// populates this from its own WakeResult when it becomes the leader.
type CoordInstance struct {
	// InstanceID is the instances.id row PK.
	InstanceID string
	// NodeID is the compute_node.id the instance lives on.
	NodeID string
	// DeploymentID is the live deployment the wake landed on.
	DeploymentID string
	// WakeID is the per-wake-attempt correlation handle.
	WakeID string
	// Port is the per-deployment override port (0 = legacy 8080).
	Port int32
	// ColdBoot is true on a cold boot; false on a snapshot restore or
	// on the already-running fast path.
	ColdBoot bool
	// StartupOOM: the app ran out of memory while this wake booted it.
	StartupOOM bool
	// SnapshotGrace: the wake cold-booted inside the snapshot grace
	// (WakeResult.SnapshotGrace).
	SnapshotGrace bool
	// Identity is the scheduler-authored deployment and placement metadata
	// shared with EnsureWake followers.
	Identity api.PlatformIdentity
}

// WakeFanout bounds how far a single burst may scale an app out.
//
// Strict single-flight (one in-flight wake per app) is the right answer
// when one instance can absorb the demand, and the wrong answer for a
// cold burst: 1000 concurrent requests against a parked app woke ONE
// instance and queued everything else behind it, so everything past that
// instance's own concurrency ceiling timed out. Measured 2026-09-04 —
// 1000 requests at 200 concurrency against a cold app returned 9.5%
// success, while the same app pre-warmed to 10 instances served 99.9%.
// The requests that got through were fast (p50 928 ms), so the ceiling
// was fan-out, never latency.
//
// MaxInFlight is the selected deployment's configured instance ceiling;
// PerVM is how many concurrent requests one instance is expected to
// absorb (the app's per_instance_concurrency, else the plan's
// ConcurrencyPerVMBound; ADR-20261022203523). Existing is the scheduler
// ledger's count for its environment across RUNNING, WAKING, and COLD_BOOTING
// when a coordinator generation begins. A zero or negative value in
// either limit field disables fan-out and restores strict single-flight,
// which is the conservative default for any caller that cannot resolve
// the app's limits.
type WakeFanout struct {
	MaxInFlight int
	PerVM       int
	Existing    int
}

// wants reports whether demand justifies starting an additional wake
// alongside the ones already running.
//
// The rule is "the instances already running or starting cannot absorb
// the callers already waiting". Deliberately NOT "any waiter starts a
// new wake": with 16 live instances and PerVM=80, a 200-request burst is
// already covered. Starting more coordinator leaders in that case caused
// the production regression that forced PR #1300 to be reverted.
//
// inFlight is the number of wakes currently running; waiting counts the
// callers queued behind them, including the one asking now.
func (f WakeFanout) wants(inFlight, waiting int) bool {
	if f.MaxInFlight <= 0 || f.PerVM <= 0 {
		return false // fan-out disabled: strict single-flight
	}
	capacity := inFlight
	if f.Existing > 0 {
		capacity += f.Existing
	}
	if capacity >= f.MaxInFlight {
		return false // at the app's instance ceiling (invariant §6.2-1)
	}
	return waiting > capacity*f.PerVM
}

// wakeCoord is the per-app wake coordinator. Mirrors pkg/gateway/gate.go's
// wakeCall shape but with a Shared Outcome instead of just an error, and
// with demand-driven fan-out (see WakeFanout) instead of a hard
// single-flight.
type wakeCoord struct {
	mu sync.Mutex
	// inflight is keyed by app and selected deployment; legacy direct
	// coordinator callers may use an app key. Its value is a
	// slice, not a single call, so a burst that outgrows one instance
	// can start additional wakes up to the app's ceiling. The common
	// case is length 1 and behaves exactly as the pre-fan-out
	// single-flight did.
	inflight map[string][]*wakeCoordCall
	cap      int
	ttl      time.Duration
}

type wakeCoordCall struct {
	// coord is a back-pointer to the owning coordinator so Complete
	// and Release can take its mutex. Without it, Complete mutates
	// the (outcome, completed) tuple outside any lock, racing with
	// Enter and Release reads. ADR-098 C12 review fix (data race
	// exposed only under -race).
	coord     *wakeCoord
	done      chan struct{}
	outcome   CoordOutcome
	waiters   int
	completed bool
	// A follower can only reuse a result for its requested environment. Calls
	// remain grouped by app so deletion and admission limits cover all scopes.
	scope string
	// existingAtStart is the ledger concurrency observed before the first
	// leader in this coordinator generation started. Every sibling copies
	// the same baseline so its own ledger reservation is never counted
	// twice as both Existing and an in-flight coordinator wake.
	existingAtStart int
}

// newWakeCoord returns a coordinator with the repo-default cap + TTL.
// The cap is intentionally identical to pkg/api/limits.go WakeQueueCap
// so a pushed-up gateway cap never silently inflates the schedd cap.
func newWakeCoord() *wakeCoord {
	return &wakeCoord{
		inflight: map[string][]*wakeCoordCall{},
		cap:      wakeCoordCap,
		ttl:      wakeCoordTTLDefault,
	}
}

// Enter attempts to register a wake for appID. The returned call is the
// coordinator handle; the caller MUST eventually call Release.
//
// enter returns:
//
//   - (call, true)  — caller is the leader. It must run ensure, then
//     Complete + close(done) exactly once (use sync.Once as belt-and-braces).
//   - (call, false) — caller is a follower. It must block on call.done and
//     call Release when it returns. The leader's outcome is available via
//     call.outcome after done is closed.
//   - (nil, false)  — ErrQueueFull. Every usable wake is already at its cap.
//
// cancel is the registrant's "I gave up" hook. If a cancel fires AFTER
// Release has dropped us to 0 waiters, the coordinator is expected to
// remove the entry. We rely on the leader's Complete to close done
// regardless; this hook is only for compliance with the "completed and
// un-drained" read on the gateway gate — wake_coord.go closes done
// inside Complete, so the leader's Complete itself is the cancellation.
func (c *wakeCoord) Enter(appID string, fanout WakeFanout) (*wakeCoordCall, bool /*leader*/, error) {
	return c.EnterScoped(appID, "", fanout)
}

func (c *wakeCoord) EnterScoped(appID, scope string, fanout WakeFanout) (*wakeCoordCall, bool /*leader*/, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// ADR-098 C11 review fix: between Complete and the last Release, a
	// call still lives in c.inflight. A new caller landing on one used
	// to receive the cached prior outcome — which can be a stale
	// instance ID if the instance has parked since. Drop completed
	// calls here so this caller either joins a live wake or starts a
	// fresh one. Followers already parked on a completed call still see
	// its outcome; Release drops them on a closed done.
	active := c.inflight[appID][:0:0]
	for _, call := range c.inflight[appID] {
		if !call.completed {
			active = append(active, call)
		}
	}
	c.inflight[appID] = active
	// Choose followers and fan-out demand only within one scope. Keep other
	// scopes in the app's list so Forget still releases the whole app.
	scoped := make([]*wakeCoordCall, 0, len(active))
	for _, call := range active {
		if call.scope == scope {
			scoped = append(scoped, call)
		}
	}

	if len(scoped) > 0 {
		// Every sibling in one generation uses the first leader's ledger
		// baseline. A fresh policy snapshot may already include reservations
		// made by these active leaders; adding it here would double-count
		// their capacity and suppress valid cold fan-out.
		fanout.Existing = scoped[0].existingAtStart
		// Pick the least-loaded live wake — with fan-out there can be
		// several, and piling every follower onto the first one would
		// hit the per-call cap while its siblings sat idle.
		best := scoped[0]
		waiting := 0
		for _, call := range scoped {
			waiting += call.waiters
			if call.waiters < best.waiters {
				best = call
			}
		}
		// Start another wake only when the ones already running cannot
		// absorb the callers queued behind them (this one included).
		if !fanout.wants(len(scoped), waiting+1) {
			if best.waiters >= c.cap {
				c.inflight[appID] = active
				return nil, false, ErrQueueFull
			}
			best.waiters++
			c.inflight[appID] = active
			return best, false, nil
		}
	}

	call := &wakeCoordCall{
		coord:           c,
		done:            make(chan struct{}),
		waiters:         1,
		scope:           scope,
		existingAtStart: fanout.Existing,
	}
	c.inflight[appID] = append(active, call)
	return call, true, nil
}

// Complete closes done exactly once with the outcome. Safe to call
// multiple times; subsequent calls are no-ops. The Engine uses this
// from a single defer at leader entry so all five completion sites
// (engine.go:1435, 1818, 1823, 1830-1831, ~1892) cannot double-close.
//
// Sets c.completed=true so the Release() path can drop the entry once
// the last follower has drained. ADR-098 C12 review fix (data
// race): the (outcome, completed) write pair was unprotected;
// Enter reads completed under coord.mu (the "drop completed entry,
// take fresh leadership" branch), Release reads completed under
// coord.mu, but Complete wrote under no lock. Take the lock
// here too. close(c.done) is a one-way channel close and stays
// outside the lock; the lock release happens-before any
// subsequent Enter / Release that observes completed=true.
func (c *wakeCoordCall) Complete(out CoordOutcome) {
	if c.coord != nil {
		c.coord.mu.Lock()
	}
	select {
	case <-c.done:
		if c.coord != nil {
			c.coord.mu.Unlock()
		}
		// Already closed; ignore.
		return
	default:
		c.outcome = out
		c.completed = true
		// close(c.done) is one-way and serialized through the
		// channel — no race possible on the close itself, but
		// callers must observe c.outcome AFTER the unlock so
		// they see the updated value. Release the lock after
		// the close to keep the synchronization point tight.
		close(c.done)
	}
	if c.coord != nil {
		c.coord.mu.Unlock()
	}
}

// Await blocks on done or ctx cancellation. Returns the leader's
// outcome (populated before done was closed) or ctx.Err().
func (c *wakeCoordCall) Await(ctx context.Context) CoordOutcome {
	select {
	case <-c.done:
		return c.outcome
	case <-ctx.Done():
		return CoordOutcome{Err: ctx.Err()}
	}
}

// Release decrements the waiter count and removes the entry only when
// completed and the last follower is gone. Followers call this on
// every path; the leader calls it after Complete.
func (c *wakeCoord) Release(appID string, call *wakeCoordCall) {
	c.mu.Lock()
	defer c.mu.Unlock()
	call.waiters--
	if !call.completed || call.waiters > 0 {
		return
	}
	// Drop just this wake; siblings started by fan-out may still be
	// running for the same app.
	calls := c.inflight[appID]
	kept := calls[:0]
	for _, other := range calls {
		if other != call {
			kept = append(kept, other)
		}
	}
	if len(kept) == 0 {
		delete(c.inflight, appID)
		return
	}
	c.inflight[appID] = kept
}

// Forget evicts the entry for appID, closing done with ErrAppDeleted so
// any followers (and the leader's await) unwind without waiting for TTL.
// The pg-notify-driven app_delete_subscriber (C6) calls this.
//
// Lock discipline: takes only wakeCoord.mu; never touches appMu. The
// pg-notify goroutine has no business holding appMu; the leader, if any,
// is mid-boot and its appMu is unlocked between Phase 3 and Phase 4 per
// the engine's 4-phase contract.
//
// Idempotent: a second call after the entry is already gone is a no-op.
func (c *wakeCoord) Forget(appID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.inflight {
		if key == appID || strings.HasPrefix(key, appID+"\x00") {
			c.forgetLocked(key)
		}
	}
}

func (c *wakeCoord) forgetLocked(appID string) {
	calls, ok := c.inflight[appID]
	if !ok {
		return
	}
	// Mark complete first so release() drops the entry the next time a
	// follower has finished Await. Closing done unblocks any Await that
	// is racing us. Fan-out means there may be several wakes in flight
	// for this app; a deleted app must unwind all of them.
	delete(c.inflight, appID)
	for _, call := range calls {
		call.completed = true
		// Close done without overwriting a leader-set outcome — if a
		// leader already populated the outcome, we preserve it.
		// Followers see ErrAppDeleted only if the leader hadn't
		// finished.
		if call.outcome.Err == nil {
			call.outcome = CoordOutcome{Err: ErrAppDeleted}
		}
		select {
		case <-call.done:
			// Already closed by the leader's Complete; do not double-close.
		default:
			close(call.done)
		}
	}
}

// TTL exposes the leader-detached ctx timeout so the engine can mint it
// once at the top of the leader's goroutine and reuse it for the
// ensure call.
func (c *wakeCoord) TTL() time.Duration { return c.ttl }

// wakeFanoutFor resolves the selected deployed environment's policy and live
// capacity. Any resolution error disables fan-out instead of guessing a limit.
func (e *Engine) wakeFanoutFor(ctx context.Context, appID string) WakeFanout {
	return e.wakeFanoutForApp(ctx, appID, nil)
}

// wakeFanoutForApp can reuse an app row already loaded by the owner gate.
func (e *Engine) wakeFanoutForApp(ctx context.Context, appID string, loadedApp *state.App) WakeFanout {
	if e == nil || e.store == nil {
		return WakeFanout{}
	}
	selected, err := e.resolveWakeEnvironment(ctx, appID, loadedApp)
	if err != nil {
		return WakeFanout{}
	}
	return e.wakeFanoutForEnvironment(selected)
}
