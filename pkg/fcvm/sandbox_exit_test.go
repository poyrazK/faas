package fcvm

import (
	"context"
	"testing"
)

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// adr: 20261116191801 amendment "headroom scales with RAM" — a session VM
// whose process exits tells its session's owner. schedd has no instance row
// for it, so no liveness report goes out.
func TestSandboxProcessExitTellsTheOwnerNotSchedd(t *testing.T) {
	m := NewManager(&fakeRunner{}, &fakeVMM{}, Paths{Kernel: "/k"}, "test", nil, nil)
	reports := 0
	m.WithLivenessSink(func(context.Context, string, string) { reports++ })
	for _, id := range []string{"sandbox-a", "sandbox-b", "sandbox-stopping"} {
		m.RegisterInstanceForTest(id, "")
		m.mu.Lock()
		m.live[id].SandboxID = id
		m.mu.Unlock()
	}

	watched := m.SandboxVMEnded("sandbox-a")
	if closed(watched) || closed(m.SandboxVMEnded("sandbox-b")) {
		t.Fatal("a running VM reads as ended")
	}
	m.ProcessExited("sandbox-a", 137)
	m.ProcessExited("sandbox-a", 137) // a repeated notification
	if !closed(watched) || !closed(m.SandboxVMEnded("sandbox-a")) {
		t.Fatal("the exit did not reach the watcher")
	}
	if closed(m.SandboxVMEnded("sandbox-b")) {
		t.Fatal("another session's VM reads as ended")
	}

	// The owner starts watching after the exit.
	m.RegisterInstanceForTest("sandbox-late", "")
	m.mu.Lock()
	m.live["sandbox-late"].SandboxID = "late"
	m.mu.Unlock()
	m.ProcessExited("sandbox-late", 137)
	if !closed(m.SandboxVMEnded("sandbox-late")) {
		t.Fatal("an exit before the watch is lost")
	}
	if !closed(m.SandboxVMEnded("sandbox-unknown")) {
		t.Fatal("an instance that is not live reads as running")
	}

	// An exit the owner asked for is not a loss.
	stopping := m.SandboxVMEnded("sandbox-stopping")
	m.mu.Lock()
	m.instanceStops = map[string]*instanceStop{"sandbox-stopping": {}}
	m.mu.Unlock()
	m.ProcessExited("sandbox-stopping", 0)
	if closed(stopping) {
		t.Fatal("a stop its owner asked for reads as a lost VM")
	}
	if reports != 0 {
		t.Fatalf("%d liveness reports for session VMs, want none", reports)
	}
	if m.LiveCount() != 4 {
		t.Fatalf("LiveCount = %d, want 4: the owner destroys the VM", m.LiveCount())
	}
}
