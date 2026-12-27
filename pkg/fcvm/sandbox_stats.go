package fcvm

// Live stats of a session VM (ADR-20261214155209 §2): host-side reads that
// never touch a frozen guest, and the guest's fs_usage for /workspace.

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// ErrNoPrivateMemory is SandboxPrivateBytes' answer when the VMM cannot read
// a VM's private memory or the instance is not live.
var ErrNoPrivateMemory = errors.New("fcvm: private memory unavailable")

// SandboxPrivateBytes is a live session VM's private memory now (anon +
// shmem of its cgroup), the measure its usage record bills.
func (m *Manager) SandboxPrivateBytes(instance string) (int64, error) {
	reader, ok := m.vmm.(AgentRunMemory)
	m.mu.Lock()
	inst := m.live[instance]
	m.mu.Unlock()
	if !ok || inst == nil {
		return 0, ErrNoPrivateMemory
	}
	return reader.VMPrivateBytes(inst.Lease)
}

// KillSandboxVM ends a session VM's process without marking it stopped, so
// its exit is handled as one nobody asked for: SandboxVMEnded closes and
// the session's owner tears the VM down. It reports false for an instance
// that is not a live session's, or a VMM that cannot end a process.
func (m *Manager) KillSandboxVM(instance string) bool {
	m.mu.Lock()
	inst := m.live[instance]
	m.mu.Unlock()
	if inst == nil || inst.SandboxID == "" {
		return false
	}
	killer, ok := m.vmm.(interface{ killProcess(instance string) })
	if !ok {
		return false
	}
	killer.killProcess(instance)
	return true
}

// SandboxFsUsage asks a session's guest how full /workspace's filesystem
// is. The caller must not ask a frozen VM: the dial would wait on it. A
// guest-init from before fs_usage answers with a *sandboxproto.GuestError.
func (m *Manager) SandboxFsUsage(ctx context.Context, instance, sandboxID string) (sandboxproto.FsUsageResult, error) {
	conn, err := m.DialSandboxSession(ctx, instance, sandboxID)
	if err != nil {
		return sandboxproto.FsUsageResult{}, err
	}
	defer func() { _ = conn.Close() }()
	var res sandboxproto.FsUsageResult
	if err := sandboxproto.Do(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpFsUsage},
		func(uint32, []byte) error { return nil }, &res); err != nil {
		return sandboxproto.FsUsageResult{}, fmt.Errorf("sandbox fs usage: %w", err)
	}
	return res, nil
}
