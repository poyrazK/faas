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
// Safety. A gate left quiet while the guest runs holds every request for
// the resume wait and then refuses it, and a quiet gate whose resume events
// reach nobody does the same. So:
//   - vmmd pauses an instance only while every gate-capable bridge of it has
//     a control connection and a live resume watcher;
//   - it reopens a quiet gate it finds when it connects to a bridge whose
//     guest it does not hold paused (after a vmmd restart, adoption has
//     resumed the guest);
//   - after a failed quiesce or reopen it reconnects and reopens, and the
//     repair pass (every shadow tick) redials lost control connections,
//     reopens stale gates and restarts stopped watchers.

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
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
	Help: "Instance bridge gate operations by vmmd (connection-survival ADR P1d): quiesce (idle, busy, error, unready), freeze (idle, busy, error, unready, unsupported), reopen (ok, error), resume (ok, error) asked by a bridge, repair (ok, error), retire (ok, error, unsupported) at teardown.",
}, []string{"op", "result"})

var instanceBridgeGateResults = map[string][]string{
	"quiesce": {"idle", "busy", "error", "unready"},
	"freeze":  {"idle", "busy", "error", "unready", "unsupported"},
	"reopen":  {"ok", "error"},
	"resume":  {"ok", "error"},
	"repair":  {"ok", "error"},
	"retire":  {"ok", "error", "unsupported"},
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

// bridgeRetireTimeout bounds a teardown's CLOSE to one bridge. The grace is
// zero: the guest is already gone.
const bridgeRetireTimeout = 2 * time.Second

// bridgeResumer is fcvm.Manager's answer to a bridge holding work.
type bridgeResumer interface {
	QuietResumeForBridge(ctx context.Context, instance string) error
}

// InstanceBridgeGate returns the bridges' side of quiet pause for
// fcvm.Manager.SetQuietBridgeGate, or nil unless FAAS_INSTANCE_BRIDGE_GATE=1
// and the VMM can resume for a bridge. It also starts resuming guests whose
// bridges hold work.
func (s *Server) InstanceBridgeGate() fcvm.QuietBridgeGate {
	if !instanceBridgeGateEnabled() || s.streamBridges == nil {
		return nil
	}
	if _, ok := s.vmm.(bridgeResumer); !ok {
		return nil
	}
	s.streamBridges.setResumer(s.resumeForBridge)
	// forwardd's exchanges reach vmmd as bridge events (bridge_events.go).
	s.streamBridges.setEventHandler(s.handleBridgeEvent, s.bridgeHTTPCap)
	return bridgeGate{m: s.streamBridges}
}

// resumeForBridge resumes instance because one of its bridges holds work at
// a quiet gate. Like a forward it marks activity first, so the pause pass
// cannot pause the guest again before the held work is admitted.
func (s *Server) resumeForBridge(instance string) {
	r, ok := s.vmm.(bridgeResumer)
	if !ok {
		return
	}
	s.beginActivity(instance)
	defer s.endActivity(instance)
	ctx, cancel := context.WithTimeout(context.Background(), bridgeResumeTimeout)
	defer cancel()
	if err := r.QuietResumeForBridge(ctx, instance); err != nil {
		instanceBridgeGateOps.WithLabelValues("resume", "error").Inc()
		s.log.Warn("vmmd: resume asked by instance bridge failed", "instance", instance, "err", err)
		return
	}
	instanceBridgeGateOps.WithLabelValues("resume", "ok").Inc()
}

type bridgeGate struct{ m *streamBridgeManager }

func (g bridgeGate) Quiesce(ctx context.Context, instance string, minIdle time.Duration) bool {
	return g.m.quiesceInstance(ctx, instance, minIdle)
}

func (g bridgeGate) Freeze(ctx context.Context, instance string) bool {
	return g.m.freezeInstance(ctx, instance)
}

func (g bridgeGate) Reopen(ctx context.Context, instance string) {
	g.m.reopenInstance(ctx, instance)
}

// gateTarget is one gate-capable bridge of an instance. client is nil while
// it has no control connection; watching reports a resume watcher.
type gateTarget struct {
	entry    *streamBridgeEntry
	client   *instancebridge.ControlClient
	watching bool
	noFreeze bool
	reports  bool
}

// gateTargets lists instance's gate-capable bridges.
func (m *streamBridgeManager) gateTargets(instance string) []gateTarget {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []gateTarget
	for _, entry := range m.entries {
		if entry.instance == instance && entry.gate && !entry.closed {
			out = append(out, gateTarget{entry, entry.control, entry.watch != nil, entry.noFreeze, entry.reports})
		}
	}
	return out
}

// quiesceInstance closes the gates of instance's bridges if each has been
// idle for minIdle. A busy, failed or unready bridge (no control connection,
// or no resume watcher to hear its held work) keeps the instance running,
// and the gates already closed are reopened. Bridges without a gate are not
// asked: their traffic passes through vmmd, whose own activity check covers
// it.
func (m *streamBridgeManager) quiesceInstance(ctx context.Context, instance string, minIdle time.Duration) bool {
	targets := m.gateTargets(instance)
	m.mu.Lock()
	needWatch := m.resumeHeld != nil
	m.mu.Unlock()
	for _, t := range targets {
		if t.client == nil || needWatch && !t.watching {
			instanceBridgeGateOps.WithLabelValues("quiesce", "unready").Inc()
			return false
		}
	}
	for i, t := range targets {
		idle, err := t.client.Quiesce(ctx, minIdle)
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

// freezeInstance freezes the gates of instance's bridges before an ADR-1151
// freeze (P1d slice 3) if each is idle, as quiesceInstance does for a quiet
// pause; a frozen gate refuses new work with instance_frozen, and the bridge
// stays through the freeze (suspend). A bridge that predates FREEZE is left
// open, and the freeze closes it as before slice 3.
func (m *streamBridgeManager) freezeInstance(ctx context.Context, instance string) bool {
	targets := m.gateTargets(instance)
	for _, t := range targets {
		if t.client == nil && !t.noFreeze {
			instanceBridgeGateOps.WithLabelValues("freeze", "unready").Inc()
			return false
		}
	}
	var frozenSoFar []gateTarget
	for _, t := range targets {
		if t.noFreeze {
			continue
		}
		// Marked before the request: a reconnect that finds the gate frozen
		// before vmmd marks the guest frozen keeps it (syncGate).
		m.setEntryFrozen(t.entry, true)
		frozen, err := t.client.Freeze(ctx, 0)
		switch {
		case errors.Is(err, instancebridge.ErrUnsupported):
			instanceBridgeGateOps.WithLabelValues("freeze", "unsupported").Inc()
			m.mu.Lock()
			t.entry.noFreeze, t.entry.frozen = true, false
			m.mu.Unlock()
			// The bridge closed the connection; its gate is still open.
			m.recoverGate(ctx, t.entry, t.client)
			continue
		case err != nil:
			instanceBridgeGateOps.WithLabelValues("freeze", "error").Inc()
			m.log.Warn("vmmd: instance bridge freeze failed; instance keeps running", "instance", instance, "err", err)
			m.setEntryFrozen(t.entry, false)
			m.recoverGate(ctx, t.entry, t.client)
		case !frozen:
			instanceBridgeGateOps.WithLabelValues("freeze", "busy").Inc()
			m.setEntryFrozen(t.entry, false)
		default:
			instanceBridgeGateOps.WithLabelValues("freeze", "idle").Inc()
			frozenSoFar = append(frozenSoFar, t)
			continue
		}
		// Reopen only the gates this pass froze.
		m.openTargets(ctx, frozenSoFar)
		return false
	}
	return true
}

func (m *streamBridgeManager) setEntryFrozen(entry *streamBridgeEntry, frozen bool) {
	m.mu.Lock()
	entry.frozen = frozen
	m.mu.Unlock()
}

// retireGates closes the gates of bridges a teardown is about to stop, so
// the bridge ends their sessions with a clean end frame naming the reason
// and a FIN to the guest, instead of a reset when the unit stops. The grace
// is zero: the guest is already gone. It runs only with the gate switch on.
func (m *streamBridgeManager) retireGates(ctx context.Context, entries []*streamBridgeEntry) {
	m.mu.Lock()
	on := m.resumeHeld != nil
	var clients []*instancebridge.ControlClient
	var retiring []*streamBridgeEntry
	for _, entry := range entries {
		if on && entry.gate && !entry.noFreeze && entry.control != nil {
			clients = append(clients, entry.control)
			retiring = append(retiring, entry)
		}
	}
	m.mu.Unlock()
	// In parallel: a wedged bridge costs the teardown one timeout, not one
	// per bridge.
	var wg sync.WaitGroup
	for i, client := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.retireGate(ctx, retiring[i], client)
		}()
	}
	wg.Wait()
}

// retireGate sends CLOSE 0 teardown to one bridge.
func (m *streamBridgeManager) retireGate(ctx context.Context, entry *streamBridgeEntry, client *instancebridge.ControlClient) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bridgeRetireTimeout)
	n, err := client.Retire(rctx, 0, instancebridge.CloseTeardown)
	cancel()
	switch {
	case errors.Is(err, instancebridge.ErrUnsupported):
		instanceBridgeGateOps.WithLabelValues("retire", "unsupported").Inc()
	case err != nil:
		instanceBridgeGateOps.WithLabelValues("retire", "error").Inc()
		m.log.Warn("vmmd: instance bridge retire failed; stopping it", "instance", entry.instance, "err", err)
	default:
		instanceBridgeGateOps.WithLabelValues("retire", "ok").Inc()
		if n > 0 {
			m.log.Info("vmmd: instance bridge ended sessions at teardown", "instance", entry.instance, "sessions", n)
		}
	}
}

// reopenInstance reopens the gates of instance's bridges, reconnecting to
// any that lost its control connection.
func (m *streamBridgeManager) reopenInstance(ctx context.Context, instance string) {
	m.openTargets(ctx, m.gateTargets(instance))
}

func (m *streamBridgeManager) openTargets(ctx context.Context, targets []gateTarget) {
	for _, t := range targets {
		m.mu.Lock()
		t.entry.frozen = false
		m.mu.Unlock()
		if t.client == nil {
			m.recoverGate(ctx, t.entry, nil)
			continue
		}
		if err := t.client.Open(ctx); err != nil {
			instanceBridgeGateOps.WithLabelValues("reopen", "error").Inc()
			m.log.Warn("vmmd: instance bridge reopen failed; reconnecting", "instance", t.entry.instance, "err", err)
			m.recoverGate(ctx, t.entry, t.client)
			continue
		}
		instanceBridgeGateOps.WithLabelValues("reopen", "ok").Inc()
	}
}

// recoverGate replaces entry's failed (or missing) control connection and
// reopens the bridge's gate on the new one. A bridge that stays unreachable
// is left without a control connection: its instance is not paused again,
// and the repair pass keeps trying.
func (m *streamBridgeManager) recoverGate(ctx context.Context, entry *streamBridgeEntry, failed *instancebridge.ControlClient) {
	if failed != nil {
		m.mu.Lock()
		if entry.control == failed {
			entry.control = nil
		}
		m.mu.Unlock()
		_ = failed.Close()
	}
	client, err := dialBridgeControl(ctx, entry)
	if err == nil {
		err = client.Open(ctx)
		if err != nil {
			_ = client.Close()
		}
	}
	if err != nil {
		instanceBridgeGateOps.WithLabelValues("reopen", "error").Inc()
		m.log.Warn("vmmd: instance bridge gate unreachable", "instance", entry.instance, "err", err)
		return
	}
	instanceBridgeGateOps.WithLabelValues("reopen", "ok").Inc()
	m.installControl(entry, client)
}

// syncGate runs on a new control connection to a gate-capable bridge. It
// reopens a quiet gate whose instance vmmd does not hold paused, and starts
// the resume watcher.
func (m *streamBridgeManager) syncGate(ctx context.Context, entry *streamBridgeEntry, client *instancebridge.ControlClient, state string) {
	switch {
	case state == instancebridge.GateQuiet && !m.instanceQuietPaused(entry.instance):
		if err := client.Open(ctx); err != nil {
			m.log.Warn("vmmd: reopening a stale quiet instance bridge gate failed", "instance", entry.instance, "err", err)
		}
	case state == instancebridge.GateFrozen && (m.entryFrozen(entry) || m.instanceFrozen(entry.instance)):
		// vmmd froze it (a freeze in progress marks the entry before the
		// guest is marked frozen), or it was adopted through a vmmd
		// restart: the thaw, or a failed freeze, reopens it.
		m.mu.Lock()
		entry.frozen = true
		m.mu.Unlock()
	case state == instancebridge.GateFrozen:
		if err := client.Open(ctx); err != nil {
			m.log.Warn("vmmd: reopening a stale frozen instance bridge gate failed", "instance", entry.instance, "err", err)
		}
	}
	m.mu.Lock()
	resume := m.resumeHeld
	m.mu.Unlock()
	if resume != nil {
		m.startResumeWatcher(ctx, entry, resume)
	}
}

// repairGates runs every shadow tick. It redials gate-capable bridges that
// lost their control connection (reopening a stale quiet gate), and
// restarts resume watchers that stopped.
func (m *streamBridgeManager) repairGates(ctx context.Context) {
	m.mu.Lock()
	var lost, unwatched []*streamBridgeEntry
	for _, entry := range m.entries {
		if !entry.gate || entry.closed {
			continue
		}
		if entry.control == nil {
			lost = append(lost, entry)
		} else if entry.watch == nil && m.resumeHeld != nil {
			unwatched = append(unwatched, entry)
		}
	}
	resume := m.resumeHeld
	m.mu.Unlock()
	for _, entry := range lost {
		client, err := dialBridgeControl(ctx, entry)
		var state string
		if err == nil {
			state, err = client.Gate(ctx)
			if err != nil {
				_ = client.Close()
			}
		}
		if err != nil {
			instanceBridgeGateOps.WithLabelValues("repair", "error").Inc()
			m.log.Debug("vmmd: instance bridge control still unavailable", "instance", entry.instance, "err", err)
			continue
		}
		instanceBridgeGateOps.WithLabelValues("repair", "ok").Inc()
		if m.installControl(entry, client) {
			m.syncGate(ctx, entry, client, state)
		}
	}
	for _, entry := range unwatched {
		m.startResumeWatcher(ctx, entry, resume)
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

// entryFrozen reports whether vmmd froze entry's gate.
func (m *streamBridgeManager) entryFrozen(entry *streamBridgeEntry) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return entry.frozen
}

// instanceFrozen reports whether vmmd holds instance frozen (ADR-1151).
func (m *streamBridgeManager) instanceFrozen(instance string) bool {
	m.mu.Lock()
	q := m.quietGate
	m.mu.Unlock()
	r, ok := q.(frozenReporter)
	if !ok {
		return false
	}
	frozen, _ := r.FrozenState(instance)
	return frozen
}

func (m *streamBridgeManager) setResumer(resume func(instance string)) {
	m.mu.Lock()
	m.resumeHeld = resume
	m.mu.Unlock()
}

// setQuietGateReader tells the manager how vmmd holds each instance's quiet
// pause, so a new control connection never reopens a gate whose guest is
// paused.
func (m *streamBridgeManager) setQuietGateReader(q quietGateReader) {
	m.mu.Lock()
	m.quietGate = q
	m.mu.Unlock()
}

// resumeWatch is one running resume watcher.
type resumeWatch struct{ cancel context.CancelFunc }

// startResumeWatcher keeps a WATCH connection to entry's bridge and resumes
// its instance for each burst the bridge holds. When the connection ends the
// watcher clears itself, so the repair pass starts another while the entry
// is open; until then the instance is not paused. The watcher outlives the
// caller's request: it stops with the entry, not with ctx.
func (m *streamBridgeManager) startResumeWatcher(ctx context.Context, entry *streamBridgeEntry, resume func(string)) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	w := &resumeWatch{cancel: cancel}
	m.mu.Lock()
	if entry.closed || entry.watch != nil {
		m.mu.Unlock()
		cancel()
		return
	}
	entry.watch = w
	m.mu.Unlock()
	go func() {
		defer func() {
			cancel()
			m.mu.Lock()
			if entry.watch == w {
				entry.watch = nil
			}
			m.mu.Unlock()
		}()
		if err := m.watchBridge(ctx, entry, resume); err != nil && ctx.Err() == nil {
			m.log.Warn("vmmd: instance bridge resume watcher stopped", "instance", entry.instance, "err", err)
		}
	}()
}

// watchResumes resumes entry's instance for each resume its bridge raises,
// until the connection or ctx ends.
func watchResumes(ctx context.Context, entry *streamBridgeEntry, resume func(string)) error {
	conn, err := dialBridgeControlConn(ctx, entry)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	hctx, hcancel := context.WithTimeout(ctx, bridgeControlDialTimeout)
	w, err := instancebridge.NewResumeWatcher(hctx, conn, entry.instance)
	hcancel()
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = w.Close() }()
	for {
		if err := w.Next(); err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		resume(entry.instance)
	}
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
