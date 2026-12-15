package vmmdgrpc

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/instancebridge"
)

// gateBridge serves a real bridge control socket for instance and returns
// its counters and an entry vmmd tracks for it.
func gateBridge(t *testing.T, ctx context.Context, m *streamBridgeManager, instance, key string) (*instancebridge.Counters, *streamBridgeEntry) {
	t.Helper()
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
	counters := &instancebridge.Counters{ResumeWait: time.Minute}
	go func() { _ = instancebridge.ServeControl(ctx, ln, instance, counters) }()
	entry := &streamBridgeEntry{key: key, instance: instance, socket: data, unit: &bridgeUnit{name: "faas-ibridge-" + key + ".service"}}
	m.mu.Lock()
	m.entries[entry.mapKey()] = entry
	m.mu.Unlock()
	return counters, entry
}

func enableBridgeGate(t *testing.T) {
	t.Helper()
	enableBridgeControl(t)
	t.Setenv(instanceBridgeGateEnv, "1")
}

type fakeQuietGate struct{ paused bool }

func (f fakeQuietGate) QuietGate(string) (bool, uint64) { return f.paused, 0 }

func TestBridgeGateQuiesceAndReopen(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newStreamBridgeManager(nil)
	counters, entry := gateBridge(t, ctx, m, "inst-1", "inst-1")
	m.connectControl(ctx, entry)
	if entry.control == nil || !entry.gate {
		t.Fatalf("control=%v gate=%v, want a gate-capable control connection", entry.control != nil, entry.gate)
	}

	end, _ := counters.AdmitRequest(ctx)
	if m.quiesceInstance(ctx, "inst-1", 0) {
		t.Fatal("quiesced an instance with a request in flight at its bridge")
	}
	end()
	if !m.quiesceInstance(ctx, "inst-1", 0) || counters.GateState() != instancebridge.GateQuiet {
		t.Fatal("did not quiesce an idle bridge")
	}
	m.reopenInstance(ctx, "inst-1")
	if counters.GateState() != instancebridge.GateOpen {
		t.Fatal("gate still quiet after reopenInstance")
	}
}

// One busy bridge keeps the instance running, and the gates already closed
// for it are reopened.
func TestBridgeGateBusyBridgeReopensTheOthers(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newStreamBridgeManager(nil)
	a, entryA := gateBridge(t, ctx, m, "inst-1", "inst-1-a")
	b, entryB := gateBridge(t, ctx, m, "inst-1", "inst-1-b")
	m.connectControl(ctx, entryA)
	m.connectControl(ctx, entryB)
	endA, _ := a.AdmitSession(ctx)
	endB, _ := b.AdmitSession(ctx)
	if m.quiesceInstance(ctx, "inst-1", 0) {
		t.Fatal("quiesced with sessions open")
	}
	endA()
	if m.quiesceInstance(ctx, "inst-1", 0) {
		t.Fatal("quiesced with one bridge still busy")
	}
	if a.GateState() != instancebridge.GateOpen || b.GateState() != instancebridge.GateOpen {
		t.Fatalf("gates %s/%s after a refused quiesce, want both open", a.GateState(), b.GateState())
	}
	endB()
	if !m.quiesceInstance(ctx, "inst-1", 0) {
		t.Fatal("did not quiesce two idle bridges")
	}
}

// A gate left quiet (vmmd restarted; adoption resumed the guest) is reopened
// when vmmd connects, unless vmmd holds the guest paused.
func TestBridgeGateConnectReopensStaleQuietGate(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := newStreamBridgeManager(nil)
	counters, entry := gateBridge(t, ctx, m, "inst-1", "inst-1")
	counters.Quiesce(0)
	m.connectControl(ctx, entry)
	if counters.GateState() != instancebridge.GateOpen {
		t.Fatal("a stale quiet gate stayed quiet after connect")
	}

	m2 := newStreamBridgeManager(nil)
	m2.setQuietGateReader(fakeQuietGate{paused: true})
	counters2, entry2 := gateBridge(t, ctx, m2, "inst-2", "inst-2")
	counters2.Quiesce(0)
	m2.connectControl(ctx, entry2)
	if counters2.GateState() != instancebridge.GateQuiet {
		t.Fatal("connect reopened the gate of a guest vmmd holds paused")
	}
}

// Work held at a quiet gate reaches vmmd as one resume; the resume reopens
// the gate and the work goes through.
func TestBridgeGateResumeWatcher(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newStreamBridgeManager(nil)
	resumed := make(chan string, 4)
	m.setResumer(func(instance string) {
		resumed <- instance
		m.reopenInstance(context.Background(), instance)
	})
	counters, entry := gateBridge(t, ctx, m, "inst-1", "inst-1")
	m.connectControl(ctx, entry)
	if !m.quiesceInstance(ctx, "inst-1", 0) {
		t.Fatal("did not quiesce")
	}
	admitted := make(chan error, 2)
	for range 2 {
		go func() {
			end, err := counters.AdmitRequest(ctx)
			if err == nil {
				end()
			}
			admitted <- err
		}()
	}
	select {
	case got := <-resumed:
		if got != "inst-1" {
			t.Fatalf("resumed %q, want inst-1", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no resume for work held at the gate")
	}
	for range 2 {
		if err := <-admitted; err != nil {
			t.Fatalf("held request: %v", err)
		}
	}
	select {
	case got := <-resumed:
		t.Fatalf("a second resume (%q) for one burst", got)
	case <-time.After(50 * time.Millisecond):
	}
	m.closeControl(entry)
}

// A slice 1 bridge reports no gate: vmmd neither asks nor waits for it.
func TestBridgeGateSkipsBridgeWithoutGate(t *testing.T) {
	enableBridgeGate(t)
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
	defer func() { _ = ln.Close() }()
	go serveSlice1Control(ln, "inst-1")
	m := newStreamBridgeManager(nil)
	entry := &streamBridgeEntry{key: "inst-1", instance: "inst-1", socket: data, unit: &bridgeUnit{name: "faas-ibridge-inst-1.service"}}
	m.entries[entry.mapKey()] = entry
	ctx := context.Background()
	m.connectControl(ctx, entry)
	if entry.control == nil || entry.gate {
		t.Fatalf("control=%v gate=%v, want a control connection without a gate", entry.control != nil, entry.gate)
	}
	if !m.quiesceInstance(ctx, "inst-1", 0) {
		t.Fatal("a bridge without a gate blocked the pause")
	}
	m.closeControl(entry)
}

// serveSlice1Control answers like a slice 1 bridge: STATS without a gate,
// and no gate requests.
func serveSlice1Control(ln net.Listener, instance string) {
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
				if line != "STATS\n" {
					_, _ = fmt.Fprintf(conn, "ERR unknown request\n")
					return
				}
				_, _ = fmt.Fprintf(conn, "STATS 0 0 0\n")
			}
		}()
	}
}
