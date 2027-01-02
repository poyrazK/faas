package fcvm

// adr: 20270101090000 §3 — what a web-mode session sends to the internet,
// counted and limited by the firewall of its namespace.

import (
	"context"
	"fmt"
	"sync"

	"github.com/onebox-faas/faas/pkg/netns"
)

// readSandboxUpload reads a namespace's count; tests replace it.
func (m *Manager) readSandboxUpload(ctx context.Context, ns string) (netns.SandboxUpload, bool, error) {
	if m.sandboxUploadRead != nil {
		return m.sandboxUploadRead(ctx, ns)
	}
	return netns.ReadSandboxUploadInNetns(ctx, ns)
}

// SandboxUpload is what the session on instance has sent to the internet.
// ok is false when its namespace counts nothing.
func (m *Manager) SandboxUpload(ctx context.Context, instance string) (u netns.SandboxUpload, ok bool, err error) {
	m.mu.Lock()
	inst := m.live[instance]
	if inst == nil || inst.SandboxID == "" || inst.Net.Netns == "" {
		m.mu.Unlock()
		return netns.SandboxUpload{}, false, nil
	}
	ns := inst.Net.Netns
	m.mu.Unlock()
	u, ok, err = m.readSandboxUpload(ctx, ns)
	if err != nil {
		return netns.SandboxUpload{}, false, fmt.Errorf("fcvm: read upload of %s: %w", instance, err)
	}
	return u, ok, nil
}

// sandboxUploadUpdate are the commands that bring nc's namespace to u's
// limit. A session from before the count starts it now. An update that does not
// count still lifts a limit in force: its sender no longer limits the session.
func (m *Manager) sandboxUploadUpdate(ctx context.Context, nc netns.Config, u SandboxNetworkUpdate) ([][]string, error) {
	if !nc.SandboxWeb || nc.Netns == "" {
		return nil, nil
	}
	have, ok, err := m.readSandboxUpload(ctx, nc.Netns)
	if err != nil {
		return nil, err
	}
	want := netns.SandboxUpload{SentBytes: have.SentBytes}
	if u.CountUpload {
		want.LimitBytes = max(u.UploadLimitBytes, 0)
	}
	switch {
	case !ok && !u.CountUpload:
		return nil, nil
	case !ok:
		return nc.SandboxUploadInstallCommands(want), nil
	case have.LimitBytes == want.LimitBytes:
		return nil, nil
	}
	return nc.SandboxUploadReplaceCommands(want, have.LimitBytes > 0), nil
}

// StartSandboxUpload counts, from u, what the web-mode session on instance
// sends from now on, unless its namespace counts already: a VM from before the
// count was wanted has no table for it.
func (m *Manager) StartSandboxUpload(ctx context.Context, instance string, u netns.SandboxUpload) error {
	m.mu.Lock()
	inst := m.live[instance]
	if inst == nil || inst.SandboxID == "" || !inst.Net.SandboxWeb || inst.Net.Netns == "" {
		m.mu.Unlock()
		return nil
	}
	if inst.sandboxNetworkMu == nil {
		inst.sandboxNetworkMu = new(sync.Mutex)
	}
	updateMu, nc, generation := inst.sandboxNetworkMu, inst.Net, inst.nativeGeneration
	m.mu.Unlock()
	updateMu.Lock()
	defer updateMu.Unlock()
	defer m.lockInstanceNetworkPolicy(inst)()
	_, counted, err := m.readSandboxUpload(ctx, nc.Netns)
	if err != nil {
		return fmt.Errorf("fcvm: read upload of %s: %w", instance, err)
	}
	if counted {
		return nil
	}
	netCtx, err := m.nativeInstanceNetworkContext(ctx, instance, generation)
	if err != nil {
		return err
	}
	if err := m.runAtomicNetworkPolicy(netCtx, nc.Netns, nc.SandboxUploadInstallCommands(u)); err != nil {
		return fmt.Errorf("fcvm: count upload of %s: %w", instance, err)
	}
	return nil
}
