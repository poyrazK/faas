package instancebridge

// The bridge's gate (connection-survival ADR §2 "Gate and counters", phase
// P1d slices 2 and 3). ADR-1151 quiet pause stops an idle instance's vCPUs.
// Once forwards reach the bridge without passing through vmmd (P2), vmmd can
// no longer see a request arrive. The bridge must therefore hold it until the
// guest runs, and must say whether the instance is idle before vmmd pauses
// it.
//
// States. An open gate admits every request and session. vmmd quiesces the
// gate before it pauses Firecracker. The bridge refuses (BUSY) while anything
// is in flight, held, or ended less than the asked idle time ago; otherwise
// it answers IDLE and the gate is quiet. A quiet gate holds each new request
// or session and raises one resume event per burst (from the first held
// arrival until none is held), however many arrive. vmmd resumes the guest
// and reopens the gate, and the held work goes through. The bridge never
// reopens a quiet gate on its own. If vmmd does not reopen it within the
// resume wait (vmmd restarting), the held work is refused with ErrResuming,
// which callers answer as a retryable 503.
//
// Slice 3 adds two states. vmmd freezes the gate before it freezes the guest
// (ADR-1151 frozen tier), on the same idle test as a quiesce. A frozen gate
// refuses new work at once with ErrFrozen (instance_frozen), which the
// gateway answers by waking the instance through schedd; vmmd reopens the
// gate after the thaw. vmmd retires the gate when the instance is torn down:
// a closing gate refuses new work with ErrClosing, lets what is open end on
// its own for a grace period (at most InstanceBridgeCloseGraceSeconds), then
// ends each remaining session with a clean end frame that names the reason
// and a FIN to the guest. Closing is final: OPEN does not leave it.
//
// Ordering. A request is counted in flight under the gate's lock while the
// gate is open, and quiesce and freeze check the counts under the same lock.
// Either the request is counted first, and they answer BUSY, or the gate
// closed first, and the request waits or is refused. A held request stays
// counted as held until it is counted in flight, so a quiesce or freeze
// between the reopen and its admission answers BUSY. Hence "never pause or
// freeze with an open session" and "one resume per burst" (the ADR's property
// tests, gate_property_test.go).

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Gate states as GATE reports them.
const (
	GateOpen    = "open"
	GateQuiet   = "quiet"
	GateFrozen  = "frozen"
	GateClosing = "closing"
)

// ErrResuming refuses work that a quiet gate held for the whole resume wait:
// vmmd did not reopen it in time. The instance is still live; a retry
// usually succeeds.
var ErrResuming = errors.New(ResumingPrefix + ": the instance is resuming; retry")

// ErrFrozen refuses work at a frozen gate. The caller wakes the instance
// (ADR-1151 thaw) and retries.
var ErrFrozen = errors.New(FrozenPrefix + ": the instance is frozen")

// ErrClosing refuses work at a closing gate: the instance is being torn
// down.
var ErrClosing = errors.New(ClosingPrefix + ": the instance is shutting down")

// DefaultResumeWait is how long a quiet gate holds new work for vmmd to
// resume the guest (api.InstanceBridgeResumeWaitSeconds).
const DefaultResumeWait = time.Duration(api.InstanceBridgeResumeWaitSeconds) * time.Second

// MaxCloseGrace caps a retirement's grace period
// (api.InstanceBridgeCloseGraceSeconds).
const MaxCloseGrace = time.Duration(api.InstanceBridgeCloseGraceSeconds) * time.Second

// retirePoll is how often a retirement checks whether open work has ended.
const retirePoll = 20 * time.Millisecond

// retired is the cause a retirement cancels a session's context with.
type retired struct{ reason string }

func (r *retired) Error() string { return "instance bridge session retired: " + r.reason }

// RetiredReason reports the reason a closing gate ended the session whose
// context is ctx (AdmitSessionContext), if it did.
func RetiredReason(ctx context.Context) (string, bool) {
	var r *retired
	if errors.As(context.Cause(ctx), &r) {
		return r.reason, true
	}
	return "", false
}

// AdmitRequest waits for the gate to admit an HTTP request, then counts it in
// flight until the returned func runs. The func is safe to call more than
// once. It fails with ErrResuming after the resume wait, with ErrFrozen or
// ErrClosing at a frozen or closing gate, or with ctx's error. A nil Counters
// admits at once and counts nothing.
func (c *Counters) AdmitRequest(ctx context.Context) (func(), error) {
	if c == nil {
		return func() {}, nil
	}
	_, end, err := c.admit(ctx, &c.inflight, false)
	return end, err
}

// AdmitSession is AdmitRequest for a raw, TCP or UDP session.
func (c *Counters) AdmitSession(ctx context.Context) (func(), error) {
	_, end, err := c.AdmitSessionContext(ctx)
	return end, err
}

// AdmitSessionContext is AdmitSession that also returns the session's
// context: a closing gate cancels it when the grace period ends, and
// RetiredReason then reports why. The session should end itself cleanly
// when it is cancelled.
func (c *Counters) AdmitSessionContext(ctx context.Context) (context.Context, func(), error) {
	if c == nil {
		return ctx, func() {}, nil
	}
	return c.admit(ctx, &c.sessions, true)
}

func (c *Counters) admit(ctx context.Context, n *atomic.Int64, session bool) (context.Context, func(), error) {
	c.mu.Lock()
	switch c.stateLocked() {
	case GateOpen:
		defer c.mu.Unlock()
		return c.countLocked(ctx, n, session)
	case GateFrozen:
		c.mu.Unlock()
		return ctx, nil, ErrFrozen
	case GateClosing:
		c.mu.Unlock()
		return ctx, nil, ErrClosing
	}
	c.held++
	if c.held == 1 {
		// A burst starts: raise one resume for all of it. A burst that ends
		// unanswered (vmmd down) leaves the next one to raise again.
		c.resumeSeq++
		c.signalLocked()
	}
	opened := c.openedLocked()
	c.mu.Unlock()

	timer := time.NewTimer(c.resumeWait())
	defer timer.Stop()
	var err error
	select {
	case <-opened:
	case <-timer.C:
		err = ErrResuming
	case <-ctx.Done():
		err = ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held--
	if err == nil {
		switch c.stateLocked() {
		case GateOpen:
			return c.countLocked(ctx, n, session)
		case GateFrozen:
			// Unreachable: freeze answers BUSY while work is held.
			err = ErrFrozen
		case GateClosing:
			err = ErrClosing
		default:
			// Unreachable: quiesce answers BUSY while work is held, so the
			// gate cannot close again between the reopen and this admission.
			err = ErrResuming
		}
	}
	c.signalLocked()
	return ctx, nil, err
}

// countLocked admits one request or session at an open gate. A session gets
// a context the gate's retirement can cancel.
func (c *Counters) countLocked(ctx context.Context, n *atomic.Int64, session bool) (context.Context, func(), error) {
	n.Add(1)
	end := c.ender(n)
	if !session {
		return ctx, end, nil
	}
	sctx, cancel := context.WithCancelCause(ctx)
	if c.live == nil {
		c.live = make(map[uint64]context.CancelCauseFunc)
	}
	c.liveSeq++
	id := c.liveSeq
	c.live[id] = cancel
	return sctx, func() {
		c.mu.Lock()
		delete(c.live, id)
		c.mu.Unlock()
		cancel(nil)
		end()
	}, nil
}

func (c *Counters) resumeWait() time.Duration {
	if c.ResumeWait > 0 {
		return c.ResumeWait
	}
	return DefaultResumeWait
}

func (c *Counters) stateLocked() string {
	if c.state == "" {
		return GateOpen
	}
	return c.state
}

// setStateLocked moves the gate to state, letting work held at a quiet gate
// go on to its outcome.
func (c *Counters) setStateLocked(state string) {
	if c.stateLocked() == GateQuiet && state != GateQuiet {
		close(c.openedLocked())
		c.opened = nil
	}
	c.state = state
	if state == GateQuiet {
		c.opened = make(chan struct{})
	}
	c.signalLocked()
}

// openedLocked is closed when the gate leaves quiet.
func (c *Counters) openedLocked() chan struct{} {
	if c.opened == nil {
		c.opened = make(chan struct{})
	}
	return c.opened
}

// signalLocked wakes the resume watchers.
func (c *Counters) signalLocked() {
	if c.changed != nil {
		close(c.changed)
	}
	c.changed = make(chan struct{})
}

// idleLocked reports whether nothing is in flight or held and the last
// request or session ended at least minIdle ago.
func (c *Counters) idleLocked(minIdle time.Duration) bool {
	if c.inflight.Load() > 0 || c.sessions.Load() > 0 || c.held > 0 {
		return false
	}
	end := c.lastEnd.Load()
	return end == 0 || c.clock().Sub(time.Unix(0, end)) >= minIdle
}

// Quiesce closes an open gate if the instance is idle: nothing in flight,
// nothing held, and the last request or session ended at least minIdle ago.
// It reports whether the gate is now quiet; a quiet gate answers true again.
// A frozen or closing gate answers false: it refuses work rather than
// holding it, so it raises no resume and a quiet pause must not rely on it.
func (c *Counters) Quiesce(minIdle time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.stateLocked() {
	case GateQuiet:
		return true
	case GateFrozen, GateClosing:
		return false
	}
	if !c.idleLocked(minIdle) {
		return false
	}
	c.setStateLocked(GateQuiet)
	return true
}

// Freeze moves an open or quiet gate to frozen on Quiesce's idle test, and
// reports whether the gate is frozen. A frozen gate answers true; a closing
// one false.
func (c *Counters) Freeze(minIdle time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.stateLocked() {
	case GateFrozen:
		return true
	case GateClosing:
		return false
	}
	if !c.idleLocked(minIdle) {
		return false
	}
	c.setStateLocked(GateFrozen)
	return true
}

// Open reopens a quiet or frozen gate and lets held work through. It is a
// no-op on an open or closing gate.
func (c *Counters) Open() {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.stateLocked() {
	case GateQuiet, GateFrozen:
		c.setStateLocked(GateOpen)
	}
}

// Retire closes the gate for good: new work is refused with ErrClosing, open
// requests and sessions get up to grace (capped at MaxCloseGrace) to end on
// their own, and then every remaining session's context is cancelled with
// reason. It returns how many sessions it ended, or ctx's error if ctx ends
// first (the gate stays closing). In-flight HTTP requests are not cut: they
// end when their handler returns or the bridge stops.
func (c *Counters) Retire(ctx context.Context, grace time.Duration, reason string) (int, error) {
	if c == nil {
		return 0, nil
	}
	c.mu.Lock()
	if c.stateLocked() != GateClosing {
		c.setStateLocked(GateClosing)
	}
	c.mu.Unlock()
	if grace > 0 {
		if err := c.awaitIdle(ctx, min(grace, MaxCloseGrace)); err != nil {
			return 0, err
		}
	}
	c.mu.Lock()
	cancels := make([]context.CancelCauseFunc, 0, len(c.live))
	for id, cancel := range c.live {
		cancels = append(cancels, cancel)
		delete(c.live, id)
	}
	c.mu.Unlock()
	cause := &retired{reason: reason}
	for _, cancel := range cancels {
		cancel(cause)
	}
	return len(cancels), nil
}

// awaitIdle waits up to grace for nothing to be in flight.
func (c *Counters) awaitIdle(ctx context.Context, grace time.Duration) error {
	deadline := time.NewTimer(grace)
	defer deadline.Stop()
	tick := time.NewTicker(retirePoll)
	defer tick.Stop()
	for c.inflight.Load() > 0 || c.sessions.Load() > 0 {
		select {
		case <-deadline.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
	return nil
}

// GateState is GateOpen, GateQuiet, GateFrozen or GateClosing.
func (c *Counters) GateState() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stateLocked()
}

// pendingResume reports the current burst's resume sequence number, whether
// work is held for it, and a channel closed at the next change.
func (c *Counters) pendingResume() (seq uint64, pending bool, changed <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.changed == nil {
		c.changed = make(chan struct{})
	}
	return c.resumeSeq, c.stateLocked() == GateQuiet && c.held > 0, c.changed
}
