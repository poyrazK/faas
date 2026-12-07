package vmmdgrpc

// Quiet pause through the instance bridges' gates (connection-survival ADR
// §2 "Gate and counters", P1d slice 2). With FAAS_INSTANCE_BRIDGE_GATE=1
// (and bridge control sockets), vmmd quiesces every gate-capable bridge of
// an instance before it pauses the guest, reopens them after each resume,
// and resumes the guest when a bridge reports work held at its gate. While
// forwards still pass through vmmd, vmmd resumes the guest before it
// forwards, so a gate never holds them; the gate matters once forwards
// reach bridges directly (P2).
//
// Safety. A gate left quiet while the guest runs would hold every request
// for the resume wait and then refuse it. So vmmd reopens a quiet gate it
// finds when it connects to a bridge whose instance is not paused (after a
// vmmd restart, adoption has resumed the guest), and after a failed quiesce
// or reopen it reconnects and reopens.

import (
	"context"
	"net"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/instancebridge"
)

const (
	instanceBridgeGateEnv = "FAAS_INSTANCE_BRIDGE_GATE"
	// bridgeResumeTimeout bounds a resume a bridge asked for; the bridge
	// holds its work for InstanceBridgeResumeWaitSeconds.
	bridgeResumeTimeout = 10 * time.Second
)

var instanceBridgeGateOps = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "vmmd_instance_bridge_gate_total",
	Help: "Instance bridge gate operations by vmmd (connection-survival ADR P1d): quiesce (idle, busy, error), reopen (ok, error), resume (ok, error) asked by a bridge.",
}, []string{"op", "result"})

var instanceBridgeGateResults = map[string][]string{
	"quiesce": {"idle", "busy", "error"},
	"reopen":  {"ok", "error"},
	"resume":  {"ok", "error"},
}

// instanceBridgeGateEnabled reports whether quiet pause uses the bridges'
// gates. It needs control sockets.
func instanceBridgeGateEnabled() bool {
	return os.Getenv(instanceBridgeGateEnv) == "1" && instanceBridgeControlEnabled()
}

// quietGateReader is the ADR-1151 pause state fcvm.Manager reports.
type quietGateReader interface {
	QuietGate(instance string) (paused bool, epoch uint64)
}

// InstanceBridgeGate returns the bridges' side of quiet pause for
// fcvm.Manager.SetQuietBridgeGate, or nil unless FAAS_INSTANCE_BRIDGE_GATE=1.
// It also starts resuming guests whose bridges hold work.
func (s *Server) InstanceBridgeGate() fcvm.QuietBridgeGate {
	if !instanceBridgeGateEnabled() || s.streamBridges == nil {
		return nil
	}
	s.streamBridges.setResumer(s.resumeForBridge)
	return bridgeGate{m: s.streamBridges}
}

// resumeForBridge resumes instance because one of its bridges holds work at
// a quiet gate. QuietResume reopens the gates when it resumes the guest; a
// gate vmmd did not close itself is reopened here once the guest runs.
func (s *Server) resumeForBridge(instance string) {
	ctx, cancel := context.WithTimeout(context.Background(), bridgeResumeTimeout)
	defer cancel()
	if err := s.resumeQuiet(ctx, instance); err != nil {
		instanceBridgeGateOps.WithLabelValues("resume", "error").Inc()
		s.log.Warn("vmmd: resume asked by instance bridge failed", "instance", instance, "err", err)
		return
	}
	instanceBridgeGateOps.WithLabelValues("resume", "ok").Inc()
	if q, ok := s.vmm.(quietGateReader); ok {
		if paused, _ := q.QuietGate(instance); paused {
			return // frozen: only a thaw resumes it
		}
	}
	s.streamBridges.reopenInstance(ctx, instance)
}

type bridgeGate struct{ m *streamBridgeManager }

func (g bridgeGate) Quiesce(ctx context.Context, instance string, minIdle time.Duration) bool {
	return g.m.quiesceInstance(ctx, instance, minIdle)
}

func (g bridgeGate) Reopen(ctx context.Context, instance string) {
	g.m.reopenInstance(ctx, instance)
}

type gateTarget struct {
	entry  *streamBridgeEntry
	client *instancebridge.ControlClient
}

// gateTargets lists instance's bridges that have a gate and a control
// connection.
func (m *streamBridgeManager) gateTargets(instance string) []gateTarget {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []gateTarget
	for _, entry := range m.entries {
		if entry.instance == instance && entry.control != nil && entry.gate && !entry.closed {
			out = append(out, gateTarget{entry, entry.control})
		}
	}
	return out
}

// quiesceInstance closes the gates of instance's bridges if each has been
// idle for minIdle. On a busy or failed bridge it reopens the gates it
// closed and reports false. Bridges without a gate are not asked: their
// traffic passes through vmmd, whose own activity check covers it.
func (m *streamBridgeManager) quiesceInstance(ctx context.Context, instance string, minIdle time.Duration) bool {
	targets := m.gateTargets(instance)
	for i, t := range targets {
		qctx, cancel := context.WithTimeout(ctx, bridgeControlReadTimeout)
		idle, err := t.client.Quiesce(qctx, minIdle)
		cancel()
		switch {
		case err != nil:
			instanceBridgeGateOps.WithLabelValues("quiesce", "error").Inc()
			m.log.Warn("vmmd: instance bridge quiesce failed; instance keeps running", "instance", instance, "err", err)
			// The bridge may have closed its gate before the answer was
			// lost: reconnect and reopen it.
			m.recoverGate(ctx, t.entry, t.client)
		case !idle:
			instanceBridgeGateOps.WithLabelValues("quiesce", "busy").Inc()
		default:
			instanceBridgeGateOps.WithLabelValues("quiesce", "idle").Inc()
			continue
		}
		m.openTargets(ctx, targets[:i])
		return false
	}
	return true
}

// reopenInstance reopens the gates of instance's bridges.
func (m *streamBridgeManager) reopenInstance(ctx context.Context, instance string) {
	m.openTargets(ctx, m.gateTargets(instance))
}

func (m *streamBridgeManager) openTargets(ctx context.Context, targets []gateTarget) {
	for _, t := range targets {
		octx, cancel := context.WithTimeout(ctx, bridgeControlReadTimeout)
		err := t.client.Open(octx)
		cancel()
		if err == nil {
			instanceBridgeGateOps.WithLabelValues("reopen", "ok").Inc()
			continue
		}
		instanceBridgeGateOps.WithLabelValues("reopen", "error").Inc()
		m.log.Warn("vmmd: instance bridge reopen failed; reconnecting", "instance", t.entry.instance, "err", err)
		m.recoverGate(ctx, t.entry, t.client)
	}
}

// recoverGate replaces entry's failed control connection and reopens the
// bridge's gate on the new one. A bridge that stays unreachable is left
// without a control connection: vmmd then pauses its instance as before,
// and the bridge refuses held work after the resume wait.
func (m *streamBridgeManager) recoverGate(ctx context.Context, entry *streamBridgeEntry, failed *instancebridge.ControlClient) {
	m.mu.Lock()
	if entry.control == failed {
		entry.control = nil
	}
	m.mu.Unlock()
	_ = failed.Close()
	client, err := dialBridgeControl(ctx, entry)
	if err == nil {
		octx, cancel := context.WithTimeout(ctx, bridgeControlReadTimeout)
		err = client.Open(octx)
		cancel()
	}
	if err != nil {
		if client != nil {
			_ = client.Close()
		}
		m.log.Warn("vmmd: instance bridge gate unreachable", "instance", entry.instance, "err", err)
		return
	}
	m.installControl(entry, client)
}

// syncGate runs on a new control connection to a gate-capable bridge. It
// reopens a quiet gate whose instance vmmd does not hold paused, and starts
// the resume watcher.
func (m *streamBridgeManager) syncGate(ctx context.Context, entry *streamBridgeEntry, client *instancebridge.ControlClient, stats instancebridge.Stats) {
	if stats.Gate == instancebridge.GateQuiet && !m.instanceQuietPaused(entry.instance) {
		octx, cancel := context.WithTimeout(ctx, bridgeControlReadTimeout)
		err := client.Open(octx)
		cancel()
		if err != nil {
			m.log.Warn("vmmd: reopening a stale quiet instance bridge gate failed", "instance", entry.instance, "err", err)
		}
	}
	m.mu.Lock()
	resume := m.resumeHeld
	m.mu.Unlock()
	if resume != nil {
		m.startResumeWatcher(entry, resume)
	}
}

// instanceQuietPaused reports whether vmmd holds instance quiet-paused.
func (m *streamBridgeManager) instanceQuietPaused(instance string) bool {
	m.mu.Lock()
	q := m.quietGate
	m.mu.Unlock()
	if q == nil {
		return false
	}
	paused, _ := q.QuietGate(instance)
	return paused
}

func (m *streamBridgeManager) setResumer(resume func(instance string)) {
	m.mu.Lock()
	m.resumeHeld = resume
	m.mu.Unlock()
}

// SetQuietGateReader tells the manager how vmmd holds each instance's quiet
// pause, so a new control connection never reopens a gate whose guest is
// paused.
func (m *streamBridgeManager) setQuietGateReader(q quietGateReader) {
	m.mu.Lock()
	m.quietGate = q
	m.mu.Unlock()
}

// startResumeWatcher keeps a WATCH connection to entry's bridge and resumes
// its instance for each burst the bridge holds, until the entry closes.
func (m *streamBridgeManager) startResumeWatcher(entry *streamBridgeEntry, resume func(string)) {
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	if entry.closed || entry.watchCancel != nil {
		m.mu.Unlock()
		cancel()
		return
	}
	entry.watchCancel = cancel
	m.mu.Unlock()
	go func() {
		defer cancel()
		conn, err := dialBridgeControlConn(ctx, entry)
		if err != nil {
			m.log.Warn("vmmd: instance bridge resume watcher unavailable", "instance", entry.instance, "err", err)
			return
		}
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stop()
		hctx, hcancel := context.WithTimeout(ctx, bridgeControlDialTimeout)
		w, err := instancebridge.NewResumeWatcher(hctx, conn, entry.instance)
		hcancel()
		if err != nil {
			_ = conn.Close()
			m.log.Warn("vmmd: instance bridge resume watcher unavailable", "instance", entry.instance, "err", err)
			return
		}
		defer func() { _ = w.Close() }()
		for w.Next() == nil {
			resume(entry.instance)
		}
	}()
}

// dialBridgeControlConn dials entry's control socket and checks the peer is
// the bridge's uid.
func dialBridgeControlConn(ctx context.Context, entry *streamBridgeEntry) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, bridgeControlDialTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(dialCtx, "unix", bridgeControlSocket(entry.socket))
	if err != nil {
		return nil, err
	}
	if err := entry.identity.verifyBridgePeer(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}
