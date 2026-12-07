package fcvm

// Quiet pause through the instance bridges' gates (connection-survival ADR
// §2 "Gate and counters", P1d slice 2). Once forwards reach an instance's
// bridge without passing through vmmd (P2), vmmd cannot see them, so a
// quiet pause first asks the bridges: each one closes its gate only if it
// has been idle, and holds new work until the resume reopens it. With no
// gate set, quiet pause works as before.

import (
	"context"
	"sync/atomic"
	"time"
)

// QuietBridgeGate is the instance bridges' side of a quiet pause.
type QuietBridgeGate interface {
	// Quiesce closes the gates of instance's bridges if each has had nothing
	// in flight for minIdle. False, or a bridge it cannot ask, keeps the
	// instance running; it reopens any gate it closed.
	Quiesce(ctx context.Context, instance string, minIdle time.Duration) bool
	// Freeze freezes the gates of instance's bridges before an ADR-1151
	// freeze (P1d slice 3) if each is idle; a frozen gate refuses new work
	// with instance_frozen. False keeps the instance running; it reopens any
	// gate it froze.
	Freeze(ctx context.Context, instance string) bool
	// Reopen reopens the gates once the guest runs again: after a quiet
	// resume, a thaw, or a failed freeze.
	Reopen(ctx context.Context, instance string)
}

type quietBridgeGateBox struct{ gate QuietBridgeGate }

// quietBridgeGate is set once the gRPC server that owns the bridges exists,
// which is after the pause pass starts.
type quietBridgeGateRef = atomic.Pointer[quietBridgeGateBox]

// SetQuietBridgeGate makes quiet pause quiesce the instance bridges' gates
// before it pauses a guest, and reopen them after every resume. Nil turns
// that off.
func (m *Manager) SetQuietBridgeGate(g QuietBridgeGate) {
	if g == nil {
		m.quietBridgeGate.Store(nil)
		return
	}
	m.quietBridgeGate.Store(&quietBridgeGateBox{gate: g})
}

// quiesceBridges asks the bridges before a pause; true without a gate.
func (m *Manager) quiesceBridges(ctx context.Context, instance string, minIdle time.Duration) bool {
	box := m.quietBridgeGate.Load()
	if box == nil {
		return true
	}
	return box.gate.Quiesce(ctx, instance, minIdle)
}

// freezeBridges asks the bridges before a freeze; true without a gate.
func (m *Manager) freezeBridges(ctx context.Context, instance string) bool {
	box := m.quietBridgeGate.Load()
	if box == nil {
		return true
	}
	return box.gate.Freeze(ctx, instance)
}

// QuietResumeForBridge answers a bridge that holds work at its quiet gate.
// It resumes a quiet-paused guest, which reopens the gates. When it resumed
// nothing, a gate is quiet that vmmd did not close (its state was lost), and
// it reopens the gates under the instance's pause lock, once it sees the
// guest running: a pause pass cannot pause the guest in between. A frozen
// or still-paused guest keeps its gates quiet. Callers mark activity first,
// as for any resume.
func (m *Manager) QuietResumeForBridge(ctx context.Context, instance string) error {
	resumed, err := m.quietResume(ctx, instance)
	if err != nil || resumed {
		return err
	}
	st := m.quietStateIfAny(instance)
	if st == nil {
		m.reopenBridges(context.WithoutCancel(ctx), instance)
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.paused.Load() {
		m.reopenBridges(context.WithoutCancel(ctx), instance)
	}
	return nil
}

// reopenBridges reopens the bridges' gates once the guest runs.
func (m *Manager) reopenBridges(ctx context.Context, instance string) {
	if box := m.quietBridgeGate.Load(); box != nil {
		box.gate.Reopen(ctx, instance)
	}
}
