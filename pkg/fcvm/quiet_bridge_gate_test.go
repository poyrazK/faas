// adr: 1151 — with the instance bridges' gates (connection-survival ADR P1d
// slice 2), a quiet pause needs every bridge idle, and every resume reopens
// the gates.
package fcvm

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeBridgeGate struct {
	mu       sync.Mutex
	busy     bool
	quiesced []time.Duration
	freezes  int
	reopens  int
}

func (g *fakeBridgeGate) Quiesce(_ context.Context, _ string, minIdle time.Duration) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.quiesced = append(g.quiesced, minIdle)
	return !g.busy
}

func (g *fakeBridgeGate) Freeze(context.Context, string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.freezes++
	return !g.busy
}

func (g *fakeBridgeGate) Reopen(context.Context, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reopens++
}

func (g *fakeBridgeGate) counts() (quiesces, reopens int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.quiesced), g.reopens
}

func TestQuietPauseNeedsIdleBridges(t *testing.T) {
	act := newFakeQuietActivity()
	v := &pausingVMM{fakeVMM: &fakeVMM{}}
	m := newQuietManager(t, v, act)
	gate := &fakeBridgeGate{busy: true}
	m.SetQuietBridgeGate(gate)
	act.set("q", 0, time.Now().Add(-time.Minute))

	m.quietPausePass(t.Context(), time.Now())
	if paused, _ := m.QuietPauseState("q"); paused || v.pauses() != 0 {
		t.Fatalf("paused=%v pauses=%d with a busy bridge, want running", paused, v.pauses())
	}

	gate.mu.Lock()
	gate.busy = false
	gate.mu.Unlock()
	m.quietPausePass(t.Context(), time.Now())
	if paused, _ := m.QuietPauseState("q"); !paused || v.pauses() != 1 {
		t.Fatalf("paused=%v pauses=%d with idle bridges, want paused", paused, v.pauses())
	}
	gate.mu.Lock()
	minIdle := gate.quiesced[len(gate.quiesced)-1]
	gate.mu.Unlock()
	if minIdle != 2*time.Second {
		t.Fatalf("bridges asked for %v idle, want the instance's quiet pause delay 2s", minIdle)
	}
	if _, reopens := gate.counts(); reopens != 0 {
		t.Fatalf("reopened %d times while paused", reopens)
	}

	if err := m.QuietResume(t.Context(), "q"); err != nil {
		t.Fatal(err)
	}
	if _, reopens := gate.counts(); reopens != 1 {
		t.Fatalf("reopens after resume = %d, want 1", reopens)
	}
	// Resuming a running instance reopens nothing.
	if err := m.QuietResume(t.Context(), "q"); err != nil {
		t.Fatal(err)
	}
	if _, reopens := gate.counts(); reopens != 1 {
		t.Fatalf("reopens after a no-op resume = %d, want 1", reopens)
	}
}

// The gates stay closed while the guest may still be paused: a failed
// resume reopens nothing, and the retry that succeeds reopens them.
func TestQuietResumeFailureKeepsBridgesQuiet(t *testing.T) {
	act := newFakeQuietActivity()
	v := &pausingVMM{fakeVMM: &fakeVMM{}}
	m := newQuietManager(t, v, act)
	gate := &fakeBridgeGate{}
	m.SetQuietBridgeGate(gate)
	act.set("q", 0, time.Now().Add(-time.Minute))
	m.quietPausePass(t.Context(), time.Now())

	v.fakeVMM.mu.Lock()
	v.fakeVMM.resumeErr = errors.New("boom")
	v.fakeVMM.mu.Unlock()
	if err := m.QuietResume(t.Context(), "q"); err == nil {
		t.Fatal("QuietResume succeeded with a failing VMM")
	}
	if _, reopens := gate.counts(); reopens != 0 {
		t.Fatalf("reopened %d times after a failed resume", reopens)
	}
	v.fakeVMM.mu.Lock()
	v.fakeVMM.resumeErr = nil
	v.fakeVMM.mu.Unlock()
	if err := m.QuietResume(t.Context(), "q"); err != nil {
		t.Fatal(err)
	}
	if _, reopens := gate.counts(); reopens != 1 {
		t.Fatalf("reopens after the successful retry = %d, want 1", reopens)
	}
}

// A failed pause that vmmd resumes at once reopens the gates it closed.
func TestQuietPauseFailureReopensBridges(t *testing.T) {
	act := newFakeQuietActivity()
	v := &pausingVMM{fakeVMM: &fakeVMM{}, pauseErr: errors.New("boom")}
	m := newQuietManager(t, v, act)
	gate := &fakeBridgeGate{}
	m.SetQuietBridgeGate(gate)
	act.set("q", 0, time.Now().Add(-time.Minute))
	m.quietPausePass(t.Context(), time.Now())
	if quiesces, reopens := gate.counts(); quiesces != 1 || reopens != 1 {
		t.Fatalf("quiesces=%d reopens=%d after a failed pause, want 1 and 1", quiesces, reopens)
	}
}

// An instance vmmd itself sees busy never asks its bridges.
func TestQuietPauseAsksBridgesOnlyWhenIdle(t *testing.T) {
	act := newFakeQuietActivity()
	v := &pausingVMM{fakeVMM: &fakeVMM{}}
	m := newQuietManager(t, v, act)
	gate := &fakeBridgeGate{}
	m.SetQuietBridgeGate(gate)
	act.set("q", 1, time.Now().Add(-time.Minute))
	m.quietPausePass(t.Context(), time.Now())
	if quiesces, _ := gate.counts(); quiesces != 0 {
		t.Fatalf("asked the bridges %d times while a request was in flight", quiesces)
	}
	m.SetQuietBridgeGate(nil)
	act.set("q", 0, time.Now().Add(-time.Minute))
	m.quietPausePass(t.Context(), time.Now())
	if v.pauses() != 1 {
		t.Fatalf("pauses = %d without a gate, want 1", v.pauses())
	}
}
