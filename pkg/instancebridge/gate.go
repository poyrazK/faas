package instancebridge

// The bridge's gate (connection-survival ADR §2 "Gate and counters", phase
// P1d slice 2). ADR-1151 quiet pause stops an idle instance's vCPUs. Once
// forwards reach the bridge without passing through vmmd (P2), vmmd can no
// longer see a request arrive. The bridge must therefore hold it until the
// guest runs, and must say whether the instance is idle before vmmd pauses
// it.
//
// States. An open gate admits every request and session. vmmd quiesces the
// gate before it pauses Firecracker. The bridge refuses (BUSY) while anything
// is in flight, held, or ended less than the asked idle time ago; otherwise
// it answers IDLE and the gate is quiet. A quiet gate holds each new request
// or session and raises one resume event per burst (from the first held
// arrival until none is held), however many arrive. vmmd resumes the guest and reopens the gate, and the held work goes
// through. The bridge never reopens a quiet gate on its own. If vmmd does not
// reopen it within the resume wait (vmmd restarting), the held work is
// refused with ErrResuming, which callers answer as a retryable 503.
//
// Ordering. A request is counted in flight under the gate's lock while the
// gate is open, and quiesce checks the counts under the same lock. Either the
// request is counted first, and quiesce answers BUSY, or the gate is quiet
// first, and the request waits. A held request stays counted as held until it
// is counted in flight, so a quiesce between the reopen and its admission
// answers BUSY. Hence "never pause with an open session" and "one resume per
// burst" (the ADR's property tests, gate_property_test.go).

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Gate states as STATS reports them.
const (
	GateOpen  = "open"
	GateQuiet = "quiet"
)

// ErrResuming refuses work that a quiet gate held for the whole resume wait:
// vmmd did not reopen it in time. The instance is still live; a retry
// usually succeeds.
var ErrResuming = errors.New("instance_resuming: the instance is resuming; retry")

// DefaultResumeWait is how long a quiet gate holds new work for vmmd to
// resume the guest (api.InstanceBridgeResumeWaitSeconds).
const DefaultResumeWait = time.Duration(api.InstanceBridgeResumeWaitSeconds) * time.Second

// AdmitRequest waits for the gate to admit an HTTP request, then counts it in
// flight until the returned func runs. The func is safe to call more than
// once. It fails with ErrResuming after the resume wait, or with ctx's
// error. A nil Counters admits at once and counts nothing.
func (c *Counters) AdmitRequest(ctx context.Context) (func(), error) {
	if c == nil {
		return func() {}, nil
	}
	return c.admit(ctx, &c.inflight)
}

// AdmitSession is AdmitRequest for a raw, TCP or UDP session.
func (c *Counters) AdmitSession(ctx context.Context) (func(), error) {
	if c == nil {
		return func() {}, nil
	}
	return c.admit(ctx, &c.sessions)
}

func (c *Counters) admit(ctx context.Context, n *atomic.Int64) (func(), error) {
	c.mu.Lock()
	if !c.quiet {
		n.Add(1)
		c.mu.Unlock()
		return c.ender(n), nil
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
	if err == nil && c.quiet {
		// Unreachable: quiesce answers BUSY while work is held, so the gate
		// cannot close again between the reopen and this admission.
		err = ErrResuming
	}
	if err != nil {
		c.signalLocked()
		return nil, err
	}
	n.Add(1)
	return c.ender(n), nil
}

func (c *Counters) resumeWait() time.Duration {
	if c.ResumeWait > 0 {
		return c.ResumeWait
	}
	return DefaultResumeWait
}

// openedLocked is closed when the gate reopens.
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

// Quiesce closes the gate if the instance is idle: nothing in flight, nothing
// held, and the last request or session ended at least minIdle ago. It
// reports whether the gate is now quiet. A quiet gate answers true again.
func (c *Counters) Quiesce(minIdle time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.quiet {
		return true
	}
	if c.inflight.Load() > 0 || c.sessions.Load() > 0 || c.held > 0 {
		return false
	}
	if end := c.lastEnd.Load(); end != 0 && c.clock().Sub(time.Unix(0, end)) < minIdle {
		return false
	}
	c.quiet = true
	c.opened = make(chan struct{})
	return true
}

// Open reopens the gate and lets the held work through. It is a no-op on an
// open gate.
func (c *Counters) Open() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.quiet {
		return
	}
	c.quiet = false
	close(c.openedLocked())
	c.opened = nil
	c.signalLocked()
}

// GateState is GateOpen or GateQuiet.
func (c *Counters) GateState() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.quiet {
		return GateQuiet
	}
	return GateOpen
}

// pendingResume reports the current burst's resume sequence number, whether
// work is held for it, and a channel closed at the next change.
func (c *Counters) pendingResume() (seq uint64, pending bool, changed <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.changed == nil {
		c.changed = make(chan struct{})
	}
	return c.resumeSeq, c.quiet && c.held > 0, c.changed
}
