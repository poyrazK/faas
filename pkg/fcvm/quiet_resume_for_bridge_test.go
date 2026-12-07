// adr: 1151 — a resume a bridge asks for (connection-survival ADR P1d slice
// 2) reopens the gates once, and never while the guest stays paused.
package fcvm

import (
	"errors"
	"testing"
	"time"
)

func TestQuietResumeForBridge(t *testing.T) {
	act := newFakeQuietActivity()
	v := &pausingVMM{fakeVMM: &fakeVMM{}}
	m := newQuietManager(t, v, act)
	gate := &fakeBridgeGate{}
	m.SetQuietBridgeGate(gate)

	// A stale gate held work for a running guest: reopened directly.
	if err := m.QuietResumeForBridge(t.Context(), "q"); err != nil {
		t.Fatal(err)
	}
	if _, reopens := gate.counts(); reopens != 1 || v.resumes() != 0 {
		t.Fatalf("running guest: reopens=%d resumes=%d, want a direct reopen and no resume", reopens, v.resumes())
	}

	// A paused guest: reopened once, through the resume.
	act.set("q", 0, time.Now().Add(-time.Minute))
	m.quietPausePass(t.Context(), time.Now())
	if err := m.QuietResumeForBridge(t.Context(), "q"); err != nil {
		t.Fatal(err)
	}
	if _, reopens := gate.counts(); reopens != 2 || v.resumes() != 1 {
		t.Fatalf("paused guest: reopens=%d resumes=%d, want one more reopen, through the resume", reopens, v.resumes())
	}

	// A failed resume leaves the guest paused and the gates quiet.
	m.quietPausePass(t.Context(), time.Now())
	v.fakeVMM.mu.Lock()
	v.fakeVMM.resumeErr = errors.New("boom")
	v.fakeVMM.mu.Unlock()
	if err := m.QuietResumeForBridge(t.Context(), "q"); err == nil {
		t.Fatal("QuietResumeForBridge succeeded with a failing VMM")
	}
	if _, reopens := gate.counts(); reopens != 2 {
		t.Fatalf("reopens after a failed resume = %d, want still 2", reopens)
	}
}
