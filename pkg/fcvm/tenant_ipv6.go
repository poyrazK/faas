package fcvm

// IPv6 egress for tenant VMs (ADR-20261213134629): which VMs get it, and the
// node check that keeps it off where the uplink cannot carry it.

import (
	"bufio"
	"context"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

// WithTenantIPv6 turns IPv6 egress on for VMs created from now on
// (FAAS_TENANT_IPV6, ADR-20261213134629 §6). cmd/vmmd checks the uplink with
// TenantIPv6Uplink first.
func (m *Manager) WithTenantIPv6(enabled bool) *Manager {
	m.tenantIPv6 = enabled
	return m
}

// tenantIPv6Default is whether a VM leaving from the node gets IPv6 on this
// node: the switch is on and tenant egress is not routed through the
// gateway interface, whose host masquerade is IPv4 only (§1, §9).
func (m *Manager) tenantIPv6Default() bool {
	if !m.tenantIPv6 {
		return false
	}
	p := netns.ActiveHostPolicyForRender()
	return p == nil || strings.TrimSpace(p.TenantEgressIface) == ""
}

// tenantIPv6For decides one VM's IPv6 egress (§1): apps without a static
// egress address, and registries- or web-mode sandbox sessions that leave
// from the node rather than through the agent egress gateway. Builders,
// executions, quarantined and rehearsal VMs stay IPv4.
func (m *Manager) tenantIPv6For(req WakeRequest) bool {
	if !m.tenantIPv6Default() || req.Quarantine || req.RehearsalRunID != "" || req.ExportDir != "" {
		return false
	}
	switch req.sandboxNetwork {
	case api.SandboxNetworkWeb, api.SandboxNetworkRegistries:
		return !m.agentEgressOn()
	}
	if req.ExecutionOnly || req.StaticEgressIP != "" {
		return false
	}
	if req.AppID == "" {
		return true
	}
	m.perAppStaticIPMu.RLock()
	pinned := m.perAppStaticIP[req.AppID] != nil || m.perAppStaticBlocked[req.AppID]
	m.perAppStaticIPMu.RUnlock()
	return !pinned
}

// resumeNetwork carries a resume hook's IPv6 request and the guest's answer
// (ADR-20261213134629 §8). The namespace decides what vmmd asks for; the
// guest's answer decides whether the resolver gives it AAAA records, so a
// snapshot booted without IPv6, or an older guest-init, stays IPv4-only.
type resumeNetwork struct {
	ipv6  bool
	guest atomic.Bool
}

type resumeNetworkContextKey struct{}

func withResumeNetwork(ctx context.Context, rn *resumeNetwork) context.Context {
	return context.WithValue(ctx, resumeNetworkContextKey{}, rn)
}

func resumeNetworkFromContext(ctx context.Context) *resumeNetwork {
	rn, _ := ctx.Value(resumeNetworkContextKey{}).(*resumeNetwork)
	return rn
}

// resumeNetworkIPv6 is the hook's ipv6 field: nil without a request, so
// a hook sent outside a wake or resume leaves the guest's eth0 as is.
func resumeNetworkIPv6(ctx context.Context) *bool {
	rn := resumeNetworkFromContext(ctx)
	if rn == nil {
		return nil
	}
	on := rn.ipv6
	return &on
}

// resumeHookWithNetwork runs a resume hook for inst and records whether the
// guest now holds its IPv6 link.
func (m *Manager) resumeHookWithNetwork(ctx context.Context, inst *Instance, run func(context.Context) error) error {
	m.mu.Lock()
	rn := &resumeNetwork{ipv6: inst.Net.IPv6}
	m.mu.Unlock()
	if err := run(withResumeNetwork(ctx, rn)); err != nil {
		return err
	}
	m.setGuestIPv6(inst, rn.ipv6 && rn.guest.Load())
	return nil
}

// setGuestIPv6 records whether inst's guest can use IPv6, which
// ResolveServiceCaller reports to the resolver.
func (m *Manager) setGuestIPv6(inst *Instance, on bool) {
	m.mu.Lock()
	changed := inst.guestIPv6 != on
	inst.guestIPv6 = on
	id := inst.Lease.Instance
	if changed && m.live[id] == inst {
		m.markAdoptionDirty(id)
	}
	m.mu.Unlock()
}

// revokeTenantIPv6 takes IPv6 egress from a running VM: the resolver stops
// giving it AAAA records, and its namespace loses the IPv6 default route,
// so a literal IPv6 address fails at once rather than leaving from the
// node's shared address. The namespace keeps its other IPv6 state.
func (m *Manager) revokeTenantIPv6(ctx context.Context, inst *Instance) {
	m.setGuestIPv6(inst, false)
	m.mu.Lock()
	ns, has := inst.Net.Netns, inst.Net.IPv6
	m.mu.Unlock()
	if !has || ns == "" {
		return
	}
	if err := m.run.Run(ctx, []string{"ip", "netns", "exec", ns, "ip", "-6", "route", "flush", "default"}); err != nil {
		m.log.Warn("fcvm: IPv6 default route not removed", "instance", inst.Lease.Instance, "err", err)
	}
}

// TenantIPv6Uplink reports the interface carrying the node's IPv6 default
// route when that interface also holds a global address, or why it cannot
// carry tenant IPv6 egress (§6). It reads /proc, so it answers "no route"
// off Linux.
func TenantIPv6Uplink() (string, error) {
	iface, err := ipv6DefaultRouteIface("/proc/net/ipv6_route")
	if err != nil {
		return "", err
	}
	ok, err := ipv6GlobalAddressOn("/proc/net/if_inet6", iface)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("IPv6 default route on %s, which holds no global IPv6 address", iface)
	}
	return iface, nil
}

// ipv6DefaultRouteIface returns the device of the first ::/0 route in an
// ipv6_route table.
func ipv6DefaultRouteIface(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("read IPv6 routes: %w", err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// dest dest_len src src_len next_hop metric refcnt use flags dev
		fields := strings.Fields(sc.Text())
		if len(fields) == 10 && fields[0] == strings.Repeat("0", 32) && fields[1] == "00" && fields[9] != "lo" {
			return fields[9], nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("read IPv6 routes: %w", err)
	}
	return "", fmt.Errorf("no IPv6 default route")
}

// ipv6GlobalAddressOn reports whether an if_inet6 table lists a global-scope
// address on iface.
func ipv6GlobalAddressOn(path, iface string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, fmt.Errorf("read IPv6 addresses: %w", err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// address ifindex prefix_len scope flags dev
		fields := strings.Fields(sc.Text())
		if len(fields) == 6 && fields[5] == iface && fields[3] == "00" {
			return true, nil
		}
	}
	return false, sc.Err()
}

// PrepareTenantIPv6Bridge readies the host side of IPv6 egress (§3, §4):
// host IPv6 forwarding must be on (Ansible sets it with the masquerade
// rule), and the tenant bridge gets bridgeIP's address in
// netns.TenantIPv6Prefix, which every namespace's IPv6 default route uses.
func (m *Manager) PrepareTenantIPv6Bridge(ctx context.Context, bridgeIP netip.Addr) error {
	raw, err := os.ReadFile("/proc/sys/net/ipv6/conf/all/forwarding")
	if err != nil {
		return fmt.Errorf("read host IPv6 forwarding: %w", err)
	}
	if strings.TrimSpace(string(raw)) != "1" {
		return fmt.Errorf("host IPv6 forwarding is off (net.ipv6.conf.all.forwarding)")
	}
	addr := netns.TenantIPv6Addr(bridgeIP)
	if !addr.IsValid() {
		return fmt.Errorf("bridge address %s is not IPv4", bridgeIP)
	}
	return m.run.Run(ctx, []string{"ip", "-6", "addr", "replace", netip.PrefixFrom(addr, netns.TenantIPv6Prefix.Bits()).String(), "dev", netns.TenantBridge, "nodad"})
}
