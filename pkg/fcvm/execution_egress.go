package fcvm

// Egress of an allowlist Run (ADR-20261224160000): the VM boots with a
// web-mode sandbox session's network, and the Run's domain names are its
// policy.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

// checkExecutionEgress refuses an allowlist wake that names no valid policy,
// or restores a snapshot: templates are captured without a network device.
func checkExecutionEgress(req ExecutionWakeRequest) error {
	if req.Snapshot != nil {
		return errors.New("fcvm: an allowlist execution cannot restore a networkless snapshot")
	}
	allow, err := api.NormalizeExecutionNetworkAllow(req.EgressAllow)
	if err != nil {
		return fmt.Errorf("fcvm: execution egress: %w", err)
	}
	if !slices.Equal(allow, req.EgressAllow) {
		return errors.New("fcvm: execution egress names are not in canonical form")
	}
	return nil
}

// confirmExecutionNetwork destroys a guest whose network is not the one its
// request asked for, before any caller code reaches it.
func (m *Manager) confirmExecutionNetwork(ctx context.Context, req ExecutionWakeRequest, inst *Instance) (*Instance, error) {
	networked := len(req.EgressAllow) > 0
	if inst == nil {
		return nil, nil
	}
	if inst.Lease.Networkless != networked && inst.Net.SandboxWeb == networked && (!networked || inst.Net.DNSGated) {
		return inst, nil
	}
	destroyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), executionDestroyTimeout)
	defer cancel()
	return nil, errors.Join(errors.New("fcvm: execution wake did not produce the requested network"), m.Destroy(destroyCtx, req.Instance))
}

// agentEgressSession names the VM an agent gateway address belongs to: its
// sandbox session, or the Run itself.
func agentEgressSession(sandboxID, instance string) string { return cmp.Or(sandboxID, instance) }

// logExecutionEgress writes the domains an allowlist Run was granted or
// refused. A Run can end between two polls of the flow log, so this line is
// what maps an abuse report to it (ADR-20261224160000 §5).
func (m *Manager) logExecutionEgress(inst *Instance) {
	if !inst.Net.SandboxWeb || inst.SandboxID != "" {
		return
	}
	var granted, refused []string
	for _, d := range m.DrainSandboxWebDomains(inst.Lease.Instance) {
		if d.Refused == "" {
			granted = append(granted, d.Domain)
		} else {
			refused = append(refused, d.Domain+" ("+d.Refused+")")
		}
	}
	m.log.Info("execution egress", "execution", inst.Lease.Instance, "account", inst.AccountID,
		"host_ip", inst.Net.HostIP.String(), "granted", granted, "refused", refused)
}
