package vmmdgrpc

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/instancebridge"
)

// A gate-capable bridge that lost its control connection (a failed reopen
// whose reconnect failed too) blocks the next pause, and the repair pass
// reconnects and reopens its stale quiet gate.
func TestBridgeGateRepairReopensLostGate(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newStreamBridgeManager(nil)
	counters, entry := gateBridge(t, ctx, m, "inst-1", "inst-1")
	m.connectControl(ctx, entry)
	if !m.quiesceInstance(ctx, "inst-1", 0) {
		t.Fatal("did not quiesce")
	}
	// The guest resumed but the reopen and its reconnect failed.
	m.mu.Lock()
	lost := entry.control
	entry.control = nil
	m.mu.Unlock()
	_ = lost.Close()

	if m.quiesceInstance(ctx, "inst-1", 0) {
		t.Fatal("paused an instance with a bridge vmmd cannot reach")
	}
	m.repairGates(ctx)
	if entry.control == nil {
		t.Fatal("repair did not reconnect")
	}
	if counters.GateState() != instancebridge.GateOpen {
		t.Fatal("repair left the stale gate quiet while the guest runs")
	}
}

// A resume watcher that stopped clears itself: the instance is not paused
// until the repair pass starts another.
func TestBridgeGateRepairRestartsWatcher(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newStreamBridgeManager(nil)
	m.setResumer(func(string) {})
	_, entry := gateBridge(t, ctx, m, "inst-1", "inst-1")
	m.connectControl(ctx, entry)
	m.mu.Lock()
	w := entry.watch
	m.mu.Unlock()
	if w == nil {
		t.Fatal("no resume watcher after connect")
	}
	w.cancel()
	waitUntil(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return entry.watch == nil })
	if m.quiesceInstance(ctx, "inst-1", 0) {
		t.Fatal("paused an instance whose held work no watcher would hear")
	}
	m.repairGates(ctx)
	m.mu.Lock()
	restarted := entry.watch != nil
	m.mu.Unlock()
	if !restarted {
		t.Fatal("repair did not restart the watcher")
	}
	if !m.quiesceInstance(ctx, "inst-1", 0) {
		t.Fatal("did not quiesce once the watcher was back")
	}
	m.closeControl(entry)
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 5s")
		}
		time.Sleep(time.Millisecond)
	}
}
