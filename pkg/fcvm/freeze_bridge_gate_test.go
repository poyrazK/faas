// adr: 1151 — with the instance bridges' gates (connection-survival ADR P1d
// slice 3), a freeze needs every bridge idle and freezes their gates, and a
// thaw or a failed freeze reopens them.
package fcvm

import (
	"errors"
	"testing"
)

func (g *fakeBridgeGate) freezeCounts() (freezes, reopens int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.freezes, g.reopens
}

func TestFreezeNeedsIdleBridges(t *testing.T) {
	v := &freezingVMM{fakeVMM: &fakeVMM{}}
	m := newFreezeManager(t, v)
	gate := &fakeBridgeGate{busy: true}
	m.SetQuietBridgeGate(gate)

	if _, err := m.Freeze(t.Context(), "f", FreezeOptions{}); !errors.Is(err, ErrInstanceBusy) {
		t.Fatalf("Freeze with a busy bridge = %v, want ErrInstanceBusy", err)
	}
	if len(v.callList()) != 0 {
		t.Fatalf("paused with a busy bridge: %v", v.callList())
	}

	gate.mu.Lock()
	gate.busy = false
	gate.mu.Unlock()
	if _, err := m.Freeze(t.Context(), "f", FreezeOptions{}); err != nil {
		t.Fatal(err)
	}
	if freezes, reopens := gate.freezeCounts(); freezes != 2 || reopens != 0 {
		t.Fatalf("freezes=%d reopens=%d after a freeze, want 2, 0", freezes, reopens)
	}
	if err := m.Thaw(t.Context(), "f"); err != nil {
		t.Fatal(err)
	}
	if _, reopens := gate.freezeCounts(); reopens != 1 {
		t.Fatalf("reopens=%d after the thaw, want 1", reopens)
	}
}

func TestFailedFreezeReopensBridges(t *testing.T) {
	v := &freezingVMM{fakeVMM: &fakeVMM{}, pauseErr: errors.New("boom")}
	m := newFreezeManager(t, v)
	gate := &fakeBridgeGate{}
	m.SetQuietBridgeGate(gate)
	if _, err := m.Freeze(t.Context(), "f", FreezeOptions{}); err == nil {
		t.Fatal("Freeze succeeded with a failing pause")
	}
	if freezes, reopens := gate.freezeCounts(); freezes != 1 || reopens != 1 {
		t.Fatalf("freezes=%d reopens=%d after a failed freeze, want 1, 1", freezes, reopens)
	}
}
