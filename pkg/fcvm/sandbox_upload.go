package fcvm

// adr: 20270101090000 §3 — what a web-mode session sends to the internet,
// counted and limited by the firewall of its namespace.

import (
	"context"
	"fmt"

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
// limit. A session from before the count starts it now.
func (m *Manager) sandboxUploadUpdate(ctx context.Context, nc netns.Config, u SandboxNetworkUpdate) ([][]string, error) {
	if !u.CountUpload || !nc.SandboxWeb || nc.Netns == "" {
		return nil, nil
	}
	have, ok, err := m.readSandboxUpload(ctx, nc.Netns)
	if err != nil {
		return nil, err
	}
	want := netns.SandboxUpload{SentBytes: have.SentBytes, LimitBytes: max(u.UploadLimitBytes, 0)}
	switch {
	case !ok:
		return nc.SandboxUploadInstallCommands(want), nil
	case have.LimitBytes == want.LimitBytes:
		return nil, nil
	}
	return nc.SandboxUploadReplaceCommands(want, have.LimitBytes > 0), nil
}
