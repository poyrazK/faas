package vmmdgrpc

// Frozen and closing bridge gates (bridge_gate.go, P1d slice 3).

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/instancebridge"
)

func TestBridgeGateFreezeKeepsBridgesThroughSuspend(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newStreamBridgeManager(nil)
	a, entryA := gateBridge(t, ctx, m, "inst-1", "inst-1-a")
	b, entryB := gateBridge(t, ctx, m, "inst-1", "inst-1-b")
	m.connectControl(ctx, entryA)
	m.connectControl(ctx, entryB)

	endB, _ := b.AdmitSession(ctx)
	if m.freezeInstance(ctx, "inst-1") {
		t.Fatal("froze an instance with a session open at a bridge")
	}
	if a.GateState() != instancebridge.GateOpen || b.GateState() != instancebridge.GateOpen {
		t.Fatalf("gates %s/%s after a refused freeze, want both open", a.GateState(), b.GateState())
	}
	endB()
	if !m.freezeInstance(ctx, "inst-1") {
		t.Fatal("did not freeze idle bridges")
	}
	if a.GateState() != instancebridge.GateFrozen || b.GateState() != instancebridge.GateFrozen {
		t.Fatalf("gates %s/%s after a freeze, want both frozen", a.GateState(), b.GateState())
	}
	if _, err := a.AdmitRequest(ctx); !errors.Is(err, instancebridge.ErrFrozen) {
		t.Fatalf("request at a frozen bridge: %v, want ErrFrozen", err)
	}

	m.suspend(ctx, "inst-1")
	m.mu.Lock()
	kept := len(m.entries)
	m.mu.Unlock()
	if kept != 2 {
		t.Fatalf("suspend closed frozen bridges: %d entries left, want 2", kept)
	}
	m.reopenInstance(ctx, "inst-1")
	if a.GateState() != instancebridge.GateOpen || b.GateState() != instancebridge.GateOpen || entryA.frozen || entryB.frozen {
		t.Fatalf("after the thaw's reopen: gates %s/%s, frozen %v/%v", a.GateState(), b.GateState(), entryA.frozen, entryB.frozen)
	}
}

// A frozen gate found on connect (vmmd restarted) stays frozen while vmmd
// holds the guest frozen, and is reopened otherwise.
func TestBridgeGateConnectSyncsFrozenGate(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, frozen := range []bool{true, false} {
		m := newStreamBridgeManager(nil)
		m.setQuietGateReader(fakeFrozenGate{frozen: frozen})
		counters, entry := gateBridge(t, ctx, m, "inst-1", "inst-1")
		counters.Freeze(0)
		m.connectControl(ctx, entry)
		want := instancebridge.GateOpen
		if frozen {
			want = instancebridge.GateFrozen
		}
		if counters.GateState() != want || entry.frozen != frozen {
			t.Fatalf("vmmd frozen=%v: gate %s, entry frozen %v; want %s", frozen, counters.GateState(), entry.frozen, want)
		}
	}
}

// A reconnect while a freeze is in progress (gate frozen, guest not yet
// marked frozen) keeps the gate vmmd froze.
func TestBridgeGateReconnectDuringFreezeKeepsTheGate(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newStreamBridgeManager(nil)
	m.setQuietGateReader(fakeFrozenGate{frozen: false})
	counters, entry := gateBridge(t, ctx, m, "inst-1", "inst-1")
	m.connectControl(ctx, entry)
	if !m.freezeInstance(ctx, "inst-1") {
		t.Fatal("did not freeze an idle bridge")
	}
	m.closeControl(entry) // the control connection drops
	m.repairGates(ctx)
	if counters.GateState() != instancebridge.GateFrozen {
		t.Fatalf("gate %s after a repair mid-freeze, want frozen", counters.GateState())
	}
}

type fakeFrozenGate struct{ frozen bool }

func (fakeFrozenGate) QuietGate(string) (bool, uint64) { return false, 0 }
func (f fakeFrozenGate) FrozenState(string) (bool, time.Time) {
	return f.frozen, time.Time{}
}

func TestBridgeGateTeardownRetiresSessions(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newStreamBridgeManager(nil)
	m.setResumer(func(string) {})
	counters, entry := gateBridge(t, ctx, m, "inst-1", "inst-1")
	m.connectControl(ctx, entry)
	sctx, end, err := counters.AdmitSessionContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	m.retireGates(ctx, []*streamBridgeEntry{entry})
	if reason, ok := instancebridge.RetiredReason(sctx); !ok || reason != instancebridge.CloseTeardown {
		t.Fatalf("session after teardown: reason %q, retired %v", reason, ok)
	}
	if counters.GateState() != instancebridge.GateClosing {
		t.Fatalf("gate %s after teardown, want closing", counters.GateState())
	}
}

// Without the gate switch a teardown stops bridges as before.
func TestBridgeGateTeardownNeedsTheSwitch(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newStreamBridgeManager(nil)
	counters, entry := gateBridge(t, ctx, m, "inst-1", "inst-1")
	m.connectControl(ctx, entry)
	m.retireGates(ctx, []*streamBridgeEntry{entry})
	if counters.GateState() != instancebridge.GateOpen {
		t.Fatalf("gate %s after a teardown without the switch, want open", counters.GateState())
	}
}

// A slice 2 bridge refuses FREEZE: vmmd freezes the instance anyway and
// closes that bridge at suspend, as before slice 3.
func TestBridgeGateFreezeWithSlice2Bridge(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newStreamBridgeManager(nil)
	dir, err := os.MkdirTemp("", "ibg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	data := filepath.Join(dir, "http.sock")
	ln, err := net.Listen("unix", bridgeControlSocket(data))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go serveSlice2Control(ln, "inst-1")
	entry := &streamBridgeEntry{key: "inst-1", instance: "inst-1", socket: data, unit: &bridgeUnit{name: "faas-ibridge-inst-1.service"}}
	m.mu.Lock()
	m.entries[entry.mapKey()] = entry
	m.mu.Unlock()
	m.connectControl(ctx, entry)
	if !entry.gate {
		t.Fatal("a slice 2 bridge read as gateless")
	}
	if !m.freezeInstance(ctx, "inst-1") {
		t.Fatal("a slice 2 bridge blocked the freeze")
	}
	m.mu.Lock()
	noFreeze, frozen := entry.noFreeze, entry.frozen
	m.mu.Unlock()
	if !noFreeze || frozen {
		t.Fatalf("noFreeze=%v frozen=%v after FREEZE was refused, want true, false", noFreeze, frozen)
	}
	if !m.freezeInstance(ctx, "inst-1") {
		t.Fatal("second freeze with a slice 2 bridge refused")
	}
}

// serveSlice2Control answers as a slice 2 bridge: GATE, QUIESCE and OPEN,
// and an error for FREEZE and CLOSE.
func serveSlice2Control(ln net.Listener, instance string) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = conn.Close() }()
			r := bufio.NewReader(conn)
			if _, err := r.ReadString('\n'); err != nil {
				return
			}
			_, _ = fmt.Fprintf(conn, "HELLO %s\n", instance)
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				switch line {
				case "STATS\n":
					_, _ = fmt.Fprintf(conn, "STATS 0 0 0\n")
				case "GATE\n":
					_, _ = fmt.Fprintf(conn, "GATE open\n")
				case "OPEN\n":
					_, _ = fmt.Fprintf(conn, "OPEN\n")
				default:
					_, _ = fmt.Fprintf(conn, "ERR unknown request\n")
					return
				}
			}
		}()
	}
}
