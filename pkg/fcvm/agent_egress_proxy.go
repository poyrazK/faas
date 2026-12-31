package fcvm

// Registration of agent VMs with the agent egress gateway's politeness proxy
// (ADR-20261117185346 §4). The proxy refuses connections from addresses it
// holds no live registration for, so vmmd registers each agent VM before it
// boots, renews the registration while the VM lives, and removes it when the
// VM is gone.

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

// AgentEgressProxy is the proxy's registration API (agentproxy.Client).
type AgentEgressProxy interface {
	Register(ctx context.Context, addr netip.Addr, accountID, sandboxID, upstream string, broker *agentproxy.BrokerSpec,
		egress netip.Addr, openWeb bool) error
	Unregister(ctx context.Context, addr netip.Addr) error
}

// agentEgressProxyTimeout bounds one registration call. A boot waits for
// it, so it is short; the proxy is one tunnel hop away.
const agentEgressProxyTimeout = 5 * time.Second

// agentEgressProxyRetryEvery is how often a registration is tried again
// while the proxy restarts, within agentEgressProxyTimeout.
const agentEgressProxyRetryEvery = 200 * time.Millisecond

// agentEgressRegistration is what the proxy holds for one address.
type agentEgressRegistration struct {
	instance  string
	accountID string
	sandboxID string
	upstream  string // the customer proxy URL, with credentials
	// broker is the session's opened credential broker
	// (ADR-20261208174206 §6), resent with every renewal: a registration
	// replaces the last one whole.
	broker *agentproxy.BrokerSpec
	// egress is the session's dedicated address (ADR-20261220090000 §5),
	// resent with every renewal.
	egress netip.Addr
	// openWeb is set while the session may reach any public site
	// (agentproxy.Registration.OpenWeb), resent with every renewal.
	openWeb bool
}

// agentEgressOpenWeb reports whether a session in network mode with these
// egress rules may reach any public site.
func agentEgressOpenWeb(network string, allow, deny []string) bool {
	return network == api.SandboxNetworkWeb && len(allow)+len(deny) == 0
}

// registerAgentEgress registers addr for a booting VM. Without a proxy it
// does nothing.
func (m *Manager) registerAgentEgress(ctx context.Context, addr netip.Addr, instance, accountID, sandboxID, upstream string,
	broker *agentproxy.BrokerSpec, egress netip.Addr, openWeb bool) error {
	s := &m.agentEgress
	if s.cfg == nil || s.cfg.Proxy == nil {
		if egress.IsValid() {
			return ErrDedicatedEgressUnavailable
		}
		if upstream != "" || broker != nil {
			return ErrEgressProxyUnavailable
		}
		return nil
	}
	reg := agentEgressRegistration{instance: instance, accountID: accountID, sandboxID: sandboxID, upstream: upstream, broker: broker,
		egress: egress, openWeb: openWeb}
	// A release restarts the proxy, or hands it to its next generation:
	// a boot in that moment waits for it instead of failing.
	ctx, cancel := context.WithTimeout(ctx, agentEgressProxyTimeout)
	defer cancel()
	for {
		err := m.registerAgentEgressOnce(ctx, addr, reg)
		if err == nil || !agentproxy.Restarting(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(agentEgressProxyRetryEvery):
		}
	}
}

// registerAgentEgressOnce makes one registration call and keeps reg for
// renewals once the proxy holds it.
func (m *Manager) registerAgentEgressOnce(ctx context.Context, addr netip.Addr, reg agentEgressRegistration) error {
	s := &m.agentEgress
	s.regMu.Lock()
	defer s.regMu.Unlock()
	if err := s.cfg.Proxy.Register(ctx, addr, reg.accountID, reg.sandboxID, reg.upstream, reg.broker, reg.egress, reg.openWeb); err != nil {
		return err
	}
	m.mu.Lock()
	if s.addrs[addr] == reg.instance {
		s.registered[addr] = reg
	}
	m.mu.Unlock()
	return nil
}

// unregisterAgentEgress removes a released address's registration, then
// frees the address. A failed removal still frees it: the registration
// expires within the proxy's TTL, and the next VM's registration replaces
// it before then.
func (m *Manager) unregisterAgentEgress(addr netip.Addr) {
	s := &m.agentEgress
	s.regMu.Lock()
	defer s.regMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), agentEgressProxyTimeout)
	err := s.cfg.Proxy.Unregister(ctx, addr)
	cancel()
	if err != nil && m.log != nil {
		m.log.Warn("fcvm: agent egress proxy kept a released address until it expires", "addr", addr.String(), "err", err)
	}
	m.mu.Lock()
	if owner, held := s.addrs[addr]; held && owner == "" {
		delete(s.addrs, addr)
	}
	m.mu.Unlock()
}

// RunAgentEgressRenewal renews every live registration until ctx ends. A
// registration that cannot be renewed expires, and the proxy then refuses
// that VM's connections: the path fails closed.
func (m *Manager) RunAgentEgressRenewal(ctx context.Context) {
	s := &m.agentEgress
	if s.cfg == nil || s.cfg.Proxy == nil {
		return
	}
	t := time.NewTicker(s.cfg.ProxyRenewEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// A rebuilt gateway namespace gets its dedicated addresses back
			// before their registrations are renewed.
			if err := m.syncAgentDedicatedEgress(ctx); err != nil && m.log != nil {
				m.log.Warn("fcvm: dedicated egress resync failed", "err", err)
			}
			if err := m.SyncAgentEdgeSources(ctx); err != nil && m.log != nil {
				m.log.Warn("fcvm: sandbox edge address resync failed", "err", err)
			}
			m.renewAgentEgress(ctx)
		}
	}
}

// renewAgentEgress renews each registration that is still current when its
// turn comes.
func (m *Manager) renewAgentEgress(ctx context.Context) {
	s := &m.agentEgress
	m.mu.Lock()
	addrs := make([]netip.Addr, 0, len(s.registered))
	for addr := range s.registered {
		addrs = append(addrs, addr)
	}
	m.mu.Unlock()
	slices.SortFunc(addrs, netip.Addr.Compare)
	for _, addr := range addrs {
		if ctx.Err() != nil {
			return
		}
		m.renewOneAgentEgress(ctx, addr)
	}
}

func (m *Manager) renewOneAgentEgress(ctx context.Context, addr netip.Addr) {
	s := &m.agentEgress
	s.regMu.Lock()
	defer s.regMu.Unlock()
	m.mu.Lock()
	reg, ok := s.registered[addr]
	m.mu.Unlock()
	if !ok {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, agentEgressProxyTimeout)
	err := s.cfg.Proxy.Register(callCtx, addr, reg.accountID, reg.sandboxID, reg.upstream, reg.broker, reg.egress, reg.openWeb)
	cancel()
	if err != nil && m.log != nil {
		m.log.Warn("fcvm: agent egress registration renewal failed", "addr", addr.String(),
			"instance", reg.instance, "err", err)
	}
}

// agentEgressAdoptableLocked reports whether inst's agent tunnel state can be
// journaled for a successor: it has none, or its address's proxy
// registration carries no customer proxy and no credential broker, so the
// successor rebuilds it from the address, account and session alone. The
// caller holds Manager.mu.
func (m *Manager) agentEgressAdoptableLocked(inst *Instance) bool {
	if !inst.agentEgressIP.IsValid() {
		return true
	}
	if inst.agentEgressSecretHeld {
		return false
	}
	s := &m.agentEgress
	if _, ok := s.dedicated[inst.agentEgressIP]; ok {
		// A dedicated address is never adopted (ADR-20261220090000 §5):
		// the successor clears what this vmmd installed for it.
		return false
	}
	if s.cfg == nil {
		return false
	}
	if s.cfg.Proxy == nil {
		return true
	}
	reg, ok := s.registered[inst.agentEgressIP]
	return ok && reg.instance == inst.Lease.Instance && reg.upstream == "" && reg.broker == nil && !reg.egress.IsValid()
}

// adoptAgentEgress gives an adopted session back its agent tunnel address
// and registers it with the gateway's proxy before the session is live, so
// its traffic keeps leaving through the tunnel and a renewal keeps the
// registration. It fails closed: a session it cannot restore is not
// adopted, and its owner resumes or ends it as before.
func (m *Manager) adoptAgentEgress(ctx context.Context, inst *Instance, raw string) error {
	s := &m.agentEgress
	cfg := s.cfg
	if cfg == nil {
		return errors.New("the agent egress gateway is off on this vmmd")
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil || !addr.Is4() {
		return fmt.Errorf("agent egress address %q", raw)
	}
	if !cfg.Slice.Contains(addr) || !addr.Less(lastAddr(cfg.Slice)) || !cfg.Slice.Addr().Next().Less(addr) {
		return fmt.Errorf("agent egress address %s is not a VM address of this node's slice %s", addr, cfg.Slice)
	}
	if !inst.Lease.HostIP.Is4() {
		// No host rule can keep a VM without an IPv4 lease on the tunnel.
		return errors.New("agent egress requires an IPv4 lease")
	}
	ctx, cancel, err := m.agentEgressAdoptPassContext(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	m.mu.Lock()
	routed := s.adopt.routed
	m.mu.Unlock()
	if !routed {
		policy := netns.ActiveHostPolicyForRender()
		if policy == nil || policy.BridgeName == "" {
			return m.failAgentEgressAdoptPass(errors.New("agent egress requires the host egress policy"))
		}
		if err := m.ensureAgentEgressRouting(ctx, policy.BridgeName, cfg.Table, cfg.IPv6); err != nil {
			return m.failAgentEgressAdoptPass(err)
		}
		m.mu.Lock()
		s.adopt.routed = true
		m.mu.Unlock()
	}
	id := inst.Lease.Instance
	m.mu.Lock()
	if owner, held := s.addrs[addr]; held && owner != id {
		m.mu.Unlock()
		return fmt.Errorf("agent egress address %s is held by %q", addr, owner)
	}
	s.addrs[addr] = id
	// Until the session is live its rule renders from starting, as a
	// booting VM's does: a host render in between keeps it on the tunnel.
	s.starting[id] = agentEgressRule(cfg, inst.Lease.HostIP, addr, inst.AccountID, inst.SandboxID)
	m.mu.Unlock()
	openWeb := inst.Net.SandboxWeb && agentEgressOpenWeb(api.SandboxNetworkWeb, inst.webAllow, inst.webDeny)
	if err := m.registerAgentEgress(ctx, addr, id, inst.AccountID, inst.SandboxID, "", nil, netip.Addr{}, openWeb); err != nil {
		m.mu.Lock()
		delete(s.starting, id)
		s.releaseLocked(id)
		m.mu.Unlock()
		return m.failAgentEgressAdoptPass(fmt.Errorf("%w: %w", errAgentEgressUnavailable, err))
	}
	m.mu.Lock()
	inst.agentEgressIP = addr
	m.mu.Unlock()
	return nil
}

// agentEgressAdoptedLiveLocked moves an adopted session's rule from starting
// onto the live instance. The caller holds Manager.mu.
func (m *Manager) agentEgressAdoptedLiveLocked(instance string) {
	if m.agentEgress.starting != nil {
		delete(m.agentEgress.starting, instance)
	}
}

// adoptedAgentEgressIPv6Revoked reports whether an adopted session on the
// tunnel must lose IPv6: it had IPv6, and this vmmd's tunnel does not carry
// it, so its IPv6 would leave from the node (tenantIPv6For's rule for a
// wake, ADR-20261213134629 amendment 2026-12-18).
func (m *Manager) adoptedAgentEgressIPv6Revoked(ctx context.Context, inst *Instance) bool {
	return inst.Net.IPv6 && inst.agentEgressIP.IsValid() && !m.agentEgressIPv6Ready(ctx)
}

// releaseAdoptedAgentEgress undoes adoptAgentEgress for a session whose
// adoption failed after it.
func (m *Manager) releaseAdoptedAgentEgress(inst *Instance) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.agentEgressAdoptedLiveLocked(inst.Lease.Instance)
	if inst.agentEgressIP.IsValid() {
		m.agentEgress.releaseLocked(inst.Lease.Instance)
		inst.agentEgressIP = netip.Addr{}
	}
}

// agentEgressAdoptBudget bounds all of one restart's tunnel adoptions.
const agentEgressAdoptBudget = 30 * time.Second

// agentEgressAdoptPassContext bounds one tunnel adoption by the restart's
// shared deadline, set by the first, and refuses it at once after an
// earlier one could not reach the gateway.
func (m *Manager) agentEgressAdoptPassContext(ctx context.Context) (context.Context, context.CancelFunc, error) {
	s := &m.agentEgress
	m.mu.Lock()
	if s.adopt.deadline.IsZero() {
		s.adopt.deadline = s.clock().Add(agentEgressAdoptBudget)
	}
	deadline, failed := s.adopt.deadline, s.adopt.failed
	m.mu.Unlock()
	if failed != nil {
		return nil, nil, fmt.Errorf("an earlier adoption could not restore the agent tunnel: %w", failed)
	}
	remaining := deadline.Sub(s.clock())
	if remaining <= 0 {
		return nil, nil, m.failAgentEgressAdoptPass(fmt.Errorf("%w: tunnel adoptions took over %s", errAgentEgressUnavailable, agentEgressAdoptBudget))
	}
	ctx, cancel := context.WithTimeout(ctx, remaining)
	return ctx, cancel, nil
}

// failAgentEgressAdoptPass records the restart's first tunnel adoption
// failure, which refuses every later one, and returns err.
func (m *Manager) failAgentEgressAdoptPass(err error) error {
	m.mu.Lock()
	if m.agentEgress.adopt.failed == nil {
		m.agentEgress.adopt.failed = err
	}
	m.mu.Unlock()
	return err
}
