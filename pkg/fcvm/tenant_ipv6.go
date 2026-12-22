package fcvm

// IPv6 egress for tenant VMs (ADR-20261213134629): which VMs get it, and the
// node check that keeps it off where the uplink cannot carry it.

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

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

// TenantIPv6 reports whether the node gives VMs IPv6 egress (WithTenantIPv6).
func (m *Manager) TenantIPv6() bool { return m.tenantIPv6 }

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
// from the node, or through an agent egress gateway that carries IPv6
// (amendment 2026-12-18). Builders,
// executions, quarantined and rehearsal VMs stay IPv4.
func (m *Manager) tenantIPv6For(ctx context.Context, req WakeRequest) bool {
	if !m.tenantIPv6Default() || req.Quarantine || req.RehearsalRunID != "" || req.ExportDir != "" || req.environmentBranch != nil {
		// A contained environment branch's inet chain drops IPv6 too.
		return false
	}
	if req.sandboxDedicatedEgress.IsValid() {
		// A dedicated address is IPv4 only (ADR-20261220090000 §5).
		return false
	}
	switch req.sandboxNetwork {
	case api.SandboxNetworkWeb, api.SandboxNetworkRegistries:
		if m.agentEgressOn() {
			// Through the agent tunnel only when it carries IPv6
			// (ADR-20261213134629 amendment 2026-12-18, G1).
			return m.agentEgressIPv6Ready(ctx)
		}
		return true
	}
	if req.ExecutionOnly || req.StaticEgressIP != "" {
		return false
	}
	if req.AppID == "" {
		return true
	}
	return !m.appStaticEgressPinned(req.AppID)
}

// appStaticEgressPinned is whether an app's egress must leave from a static
// address (or is blocked waiting for one), which is IPv4 only.
func (m *Manager) appStaticEgressPinned(appID string) bool {
	m.perAppStaticIPMu.RLock()
	defer m.perAppStaticIPMu.RUnlock()
	return m.perAppStaticIP[appID] != nil || m.perAppStaticBlocked[appID]
}

var globalUnicastV6 = netip.MustParsePrefix("2000::/3")

// allowlistClosesIPv6 reports whether an app egress allowlist leaves the
// ip6 family nothing to reach: it names prefixes, none of them IPv6.
func allowlistClosesIPv6(allowlist []netip.Prefix) bool {
	for _, p := range allowlist {
		if p.Addr().Is6() && !p.Addr().Is4In6() {
			return false
		}
	}
	return len(allowlist) > 0
}

// tenantIPv6BridgeRecheck is how long a confirmed bridge address is trusted
// before a wake reads /proc again.
const tenantIPv6BridgeRecheck = 10 * time.Second

// ensureTenantIPv6Bridge confirms the tenant bridge still holds its IPv6
// address, which every namespace's IPv6 default route uses, and restores
// it when something recreated or flushed the bridge. A VM gets IPv6 only
// when the address is there (§3).
func (m *Manager) ensureTenantIPv6Bridge(ctx context.Context) bool {
	m.tenantIPv6BridgeMu.Lock()
	defer m.tenantIPv6BridgeMu.Unlock()
	addr := m.tenantIPv6BridgeAddr
	if !addr.IsValid() {
		return false
	}
	now := time.Now()
	if now.Sub(m.tenantIPv6BridgeSeen) < tenantIPv6BridgeRecheck {
		return true
	}
	if ok, err := ipv6AddressOn("/proc/net/if_inet6", netns.TenantBridge, addr.Addr()); err == nil && ok {
		m.tenantIPv6BridgeSeen = now
		return true
	}
	if err := m.run.Run(ctx, []string{"ip", "-6", "addr", "replace", addr.String(), "dev", netns.TenantBridge, "nodad"}); err != nil {
		m.log.Warn("fcvm: tenant bridge lost its IPv6 address; new VMs get IPv4 only", "event", "tenant_ipv6_bridge_missing", "err", err)
		return false
	}
	m.log.Warn("fcvm: restored the tenant bridge's IPv6 address", "event", "tenant_ipv6_bridge_restored", "address", addr.String())
	m.tenantIPv6BridgeSeen = now
	return true
}

// ipv6AddressOn reports whether an if_inet6 table lists addr on iface.
func ipv6AddressOn(path, iface string, addr netip.Addr) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	want := hex.EncodeToString(addr.AsSlice())
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 6 && fields[5] == iface && fields[0] == want {
			return true, nil
		}
	}
	return false, nil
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

// tenantIPv6StageMarker is the console line guest-init writes once eth0
// holds the inner IPv6 link (guestStage("ipv6")).
const tenantIPv6StageMarker = "guest-init: stage ipv6"

// guestIPv6BootWatch bounds how long a cold boot's console is watched for
// the marker; guest-init writes it before the workload starts.
const guestIPv6BootWatch = 2 * time.Minute

// consoleMarkerChecker reads a guest's console for a guest-init stage line;
// *JailerVMM implements it.
type consoleMarkerChecker interface {
	consoleShows(instance, marker string) bool
}

// watchGuestIPv6Boot confirms a cold-booted guest's IPv6 link from its
// console (ADR-20261213134629 §8): guest-init writes the stage line only
// after the address and route are in place, so a guest whose link failed,
// or an older guest-init that ignores faas.ipv6=1, stays IPv4 to the
// resolver. It marks the booting network owner, or the published instance,
// whichever holds the namespace when the line appears. A workload that
// prints the line itself gains only AAAA answers for its own lookups.
func (m *Manager) watchGuestIPv6Boot(ctx context.Context, id, netnsName string) {
	checker, ok := m.vmm.(consoleMarkerChecker)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), guestIPv6BootWatch)
	go func() {
		defer cancel()
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		seen := false
		for {
			// Once seen, the line may scroll out of the console tail; wait
			// for a network owner instead (a sandbox session has none until
			// it is published).
			seen = seen || checker.consoleShows(id, tenantIPv6StageMarker)
			if seen && m.confirmGuestIPv6Boot(id, netnsName) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

// confirmGuestIPv6Boot marks the owner of id's namespace as holding its IPv6
// link, unless it lost IPv6 in the meantime. It reports false while the
// namespace has no owner yet.
func (m *Manager) confirmGuestIPv6Boot(id, netnsName string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	owner := m.resolvedEgressOwnerLocked(id)
	if owner == nil || owner.Net.Netns != netnsName {
		return false
	}
	if owner.Net.IPv6 && !owner.ipv6Revoked && !owner.guestIPv6 {
		owner.guestIPv6 = true
		if m.live[id] == owner {
			m.markAdoptionDirty(id)
		}
	}
	return true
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
	rn := &resumeNetwork{ipv6: inst.Net.IPv6 && !inst.ipv6Revoked}
	m.mu.Unlock()
	if err := run(withResumeNetwork(ctx, rn)); err != nil {
		return err
	}
	m.setGuestIPv6(inst, rn.ipv6 && rn.guest.Load())
	return nil
}

// setGuestIPv6 records whether inst's guest can use IPv6, which
// ResolveServiceCaller reports to the resolver. A revoked VM stays off,
// even when a hook that started before the revoke answers after it.
func (m *Manager) setGuestIPv6(inst *Instance, on bool) {
	m.mu.Lock()
	on = on && !inst.ipv6Revoked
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
	m.mu.Lock()
	revokedNow := !inst.ipv6Revoked
	inst.ipv6Revoked = true
	ns, has := inst.Net.Netns, inst.Net.IPv6
	id := inst.Lease.Instance
	if revokedNow && m.live[id] == inst {
		m.markAdoptionDirty(id)
	}
	m.mu.Unlock()
	m.setGuestIPv6(inst, false)
	if !has || ns == "" {
		return
	}
	if err := m.run.Run(ctx, []string{"ip", "netns", "exec", ns, "ip", "-6", "route", "flush", "default"}); err != nil {
		m.log.Warn("fcvm: IPv6 default route not removed", "instance", inst.Lease.Instance, "err", err)
	}
}

// TenantIPv6Uplink reports the interface carrying the main table's IPv6
// default route when that interface also holds a global address, or why it
// cannot carry tenant IPv6 egress (§6). Forwarded tenant IPv6 follows the
// main table, so only its default counts: /proc/net/ipv6_route also lists
// policy tables' defaults (the agent egress gateway's table 51821 has one
// out wg-agent) without naming their table, so the main table is asked for
// by name. Off Linux there is no ip(8) route table, so it answers an error.
func TenantIPv6Uplink(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ip", "-6", "route", "show", "default", "table", "main").Output()
	if err != nil {
		return "", fmt.Errorf("read the main table's IPv6 default route: %w", err)
	}
	return tenantIPv6UplinkFrom(string(out), "/proc/net/if_inet6")
}

// tenantIPv6UplinkFrom checks `ip -6 route show default table main` output
// against an if_inet6 table.
func tenantIPv6UplinkFrom(mainDefaults, addrsPath string) (string, error) {
	iface, ok := defaultRouteDev(mainDefaults)
	if !ok {
		return "", errors.New("no IPv6 default route in the main table")
	}
	ok, err := ipv6GlobalAddressOn(addrsPath, iface)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("IPv6 default route on %s, which holds no global IPv6 address", iface)
	}
	return iface, nil
}

// defaultRouteDev returns the first device named in `ip route show default`
// output: the route's own `dev`, or its first nexthop's for a multipath
// route. A default out lo (unreachable, blackhole) is no uplink.
func defaultRouteDev(out string) (string, bool) {
	fields := strings.Fields(out)
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] == "dev" && fields[i+1] != "lo" {
			return fields[i+1], true
		}
	}
	return "", false
}

// if_inet6 address flags (IFA_F_*) that make an address unusable as a
// masquerade source.
const (
	ifaFlagDADFailed  = 0x08
	ifaFlagDeprecated = 0x20
	ifaFlagTentative  = 0x40
)

// ipv6GlobalAddressOn reports whether an if_inet6 table lists a usable
// global unicast address on iface: global scope, in 2000::/3 (the kernel
// gives ULA addresses global scope too), and not tentative, deprecated or
// failed duplicate detection.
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
		if len(fields) != 6 || fields[5] != iface || fields[3] != "00" {
			continue
		}
		flags, err := strconv.ParseUint(fields[4], 16, 32)
		if err != nil || flags&(ifaFlagDADFailed|ifaFlagDeprecated|ifaFlagTentative) != 0 {
			continue
		}
		raw, err := hex.DecodeString(fields[0])
		if err != nil || len(raw) != 16 {
			continue
		}
		if addr := netip.AddrFrom16([16]byte(raw)); globalUnicastV6.Contains(addr) {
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
	prefix := netip.PrefixFrom(addr, netns.TenantIPv6Prefix.Bits())
	if err := m.run.Run(ctx, []string{"ip", "-6", "addr", "replace", prefix.String(), "dev", netns.TenantBridge, "nodad"}); err != nil {
		return err
	}
	m.tenantIPv6BridgeMu.Lock()
	m.tenantIPv6BridgeAddr, m.tenantIPv6BridgeSeen = prefix, time.Now()
	m.tenantIPv6BridgeMu.Unlock()
	return nil
}
