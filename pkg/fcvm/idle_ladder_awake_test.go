// adr: 20261107122928 — amendment 9: the ladder names why an instance it
// measures is awake, for vmmd to tag each resource minute with.
package fcvm

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestIdleAwakeReason(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	counters := newFakeGuardCounters()
	m := &Manager{idleAppsOn: true, idleCPU: counters, idleNet: counters, idleStates: map[string]*idleLadderState{}}
	state := func(idle time.Duration, quietPause time.Duration, guarded bool, verdict idleGuardVerdict) *idleLadderState {
		inst := &Instance{QuietPauseAfter: quietPause, IdleLadderGuardedPause: guarded}
		st := &idleLadderState{inst: inst, idle: idle, l1: time.Second}
		if idle > 0 {
			st.idleFrom = now.Add(-idle)
		}
		st.guard.verdict = verdict
		return st
	}
	m.idleStates["busy"] = state(0, 0, true, idleGuardNone)
	m.idleStates["just-served"] = state(500*time.Millisecond, 0, true, idleGuardNone)
	m.idleStates["function"] = state(5*time.Second, 250*time.Millisecond, false, idleGuardNone)
	m.idleStates["cpu"] = state(5*time.Second, 0, true, idleGuardCPU)
	m.idleStates["net"] = state(5*time.Second, 0, true, idleGuardNet)
	m.idleStates["guard-paused"] = state(5*time.Second, 0, true, idleGuardPaused)
	m.idleStates["no-window"] = state(5*time.Second, 0, true, idleGuardUnknown)
	m.idleStates["declared"] = state(5*time.Second, 0, false, idleGuardNone)

	for id, want := range map[string]string{
		"busy":         api.AwakeReasonRequests,
		"just-served":  api.AwakeReasonRequests,
		"function":     api.AwakeReasonPausable,
		"cpu":          api.AwakeReasonCPU,
		"net":          api.AwakeReasonNet,
		"guard-paused": api.AwakeReasonPausable,
		"no-window":    "",
		"declared":     api.AwakeReasonNotPaused,
		"unknown":      "",
	} {
		if got := m.IdleAwakeReason(id); got != want {
			t.Errorf("%s: awake reason = %q, want %q", id, got, want)
		}
	}

	// Without the guard's counters, or with guarded pausing off on the
	// node, an app that declared no pause is not measured: its pause
	// setting is not what keeps it running. A declared pause still is.
	m.idleCPU = nil
	if got := m.IdleAwakeReason("cpu"); got != "" {
		t.Fatalf("guard off: awake reason = %q, want none", got)
	}
	m.idleCPU, m.idleAppsOn = counters, false
	if got := m.IdleAwakeReason("net"); got != "" {
		t.Fatalf("apps off: awake reason = %q, want none", got)
	}
	if got := m.IdleAwakeReason("declared"); got != api.AwakeReasonNotPaused {
		t.Fatalf("apps off, declared pause: awake reason = %q, want %q", got, api.AwakeReasonNotPaused)
	}
}
