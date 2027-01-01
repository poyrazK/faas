package fcvm

// Dedicated sandbox egress addresses (ADR-20261220090000 §5). An account's
// dedicated address A is routed by the provider to this node. vmmd routes A
// into the node-placed agent gateway's namespace, adds it there, and maps
// each session holding it from its tunnel address to A: agentproxyd dials
// the session's proxied connections from A, and vmmd's own table in the
// namespace source-NATs its forwarded traffic to A ahead of the gateway's
// shared addresses. The host forwards A out unmasqueraded and answers ARP
// for it on the public interface.

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/netns"
)

// AgentDedicatedEgress is the node-placed agent gateway a dedicated address
// is routed into. Nil in AgentEgressConfig refuses dedicated sessions.
type AgentDedicatedEgress struct {
	// Netns is the gateway's namespace, faas-agentgw.
	Netns string
	// HostIface is the host end of the gateway's uplink veth, agwup-h.
	HostIface string
	// PeerIface is the namespace end, agwup-g, which holds the addresses.
	PeerIface string
	// PeerAddr is PeerIface's own address, the route's next hop.
	PeerAddr netip.Addr
	// PublicIface is the host interface the provider delivers A on.
	PublicIface string
	// EdgeSources, when valid, is agentproxy.EdgeSources: the proxy calls
	// the node's own edge from an address there, one per session
	// (ADR-20261230090000).
	EdgeSources netip.Prefix
}

// ErrDedicatedEgressUnavailable refuses a session whose dedicated egress
// address this node cannot carry: no node-placed agent gateway, no proxy to
// register it with, or an address the gateway would not take. The session
// never leaves from a shared address in its place.
var ErrDedicatedEgressUnavailable = errors.New("static_egress_unavailable: this node cannot send the session from its dedicated egress address")

// agentDedicatedLabelSuffix marks the namespace addresses vmmd added, so a
// restarted vmmd finds and removes the ones it left (agent sessions are
// never adopted).
const agentDedicatedLabelSuffix = ":sd"

func (d *AgentDedicatedEgress) validate() error {
	switch {
	case strings.TrimSpace(d.Netns) == "" || strings.TrimSpace(d.HostIface) == "" || strings.TrimSpace(d.PeerIface) == "" ||
		strings.TrimSpace(d.PublicIface) == "":
		return errors.New("fcvm: dedicated egress needs the gateway namespace and its interfaces")
	case len(d.PeerIface)+len(agentDedicatedLabelSuffix) > 15:
		return fmt.Errorf("fcvm: dedicated egress interface %q is too long to label", d.PeerIface)
	case !d.PeerAddr.Is4():
		return errors.New("fcvm: dedicated egress needs the namespace's uplink IPv4 address")
	}
	return nil
}

// SyncAgentEdgeSources routes EdgeSources between the host and the gateway
// namespace, where the proxy binds them. The host's route comes first: a
// proxy that can bind an address must get its answers back. Both steps are
// idempotent, so it also repairs a rebuilt namespace; until then the proxy
// uses its shared address.
func (m *Manager) SyncAgentEdgeSources(ctx context.Context) error {
	cfg := m.agentEgress.cfg
	if cfg == nil || cfg.Dedicated == nil || !cfg.Dedicated.EdgeSources.IsValid() {
		return nil
	}
	d := cfg.Dedicated
	for _, argv := range [][]string{
		{"ip", "route", "replace", d.EdgeSources.String(), "via", d.PeerAddr.String(), "dev", d.HostIface},
		{"ip", "-n", d.Netns, "route", "replace", "local", d.EdgeSources.String(), "dev", "lo"},
	} {
		if err := m.run.Run(ctx, argv); err != nil {
			return fmt.Errorf("fcvm: route sandboxes' edge addresses: %w", err)
		}
	}
	return nil
}

func (d *AgentDedicatedEgress) label() string { return d.PeerIface + agentDedicatedLabelSuffix }

// agentDedicatedPairsLocked are the tunnel address → dedicated address
// pairs of every live and booting agent VM. The caller holds m.mu.
func (m *Manager) agentDedicatedPairsLocked() map[netip.Addr]netip.Addr {
	out := make(map[netip.Addr]netip.Addr, len(m.agentEgress.dedicated))
	for agent, egress := range m.agentEgress.dedicated {
		if owner, held := m.agentEgress.addrs[agent]; held && owner != "" {
			out[agent] = egress
		}
	}
	return out
}

// agentDedicatedAddrsLocked are the dedicated addresses in use, sorted, for
// the host policy. The caller holds m.mu.
func (m *Manager) agentDedicatedAddrsLocked() []netip.Addr {
	if m.agentEgress.cfg == nil || m.agentEgress.cfg.Dedicated == nil {
		return nil
	}
	seen := map[netip.Addr]bool{}
	var out []netip.Addr
	for _, egress := range m.agentDedicatedPairsLocked() {
		if !seen[egress] {
			seen[egress] = true
			out = append(out, egress)
		}
	}
	slices.SortFunc(out, netip.Addr.Compare)
	return out
}

// syncAgentDedicatedEgress makes the host and the gateway namespace hold
// exactly the dedicated addresses live sessions use, and maps each session
// to its address. Every step is idempotent, so it also repairs a gateway
// whose namespace was rebuilt.
func (m *Manager) syncAgentDedicatedEgress(ctx context.Context) error {
	cfg := m.agentEgress.cfg
	if cfg == nil || cfg.Dedicated == nil {
		return nil
	}
	d := cfg.Dedicated
	s := &m.agentEgress
	s.dedicatedMu.Lock()
	defer s.dedicatedMu.Unlock()
	// Read under dedicatedMu: a sync that waited with an older list would
	// remove the address a newer one had just installed.
	m.mu.Lock()
	pairs := m.agentDedicatedPairsLocked()
	m.mu.Unlock()
	want := map[netip.Addr]bool{}
	for _, egress := range pairs {
		want[egress] = true
	}
	for _, a := range sortedAddrs(want) {
		for _, argv := range [][]string{
			{"ip", "-n", d.Netns, "addr", "replace", a.String() + "/32", "dev", d.PeerIface, "label", d.label()},
			{"ip", "route", "replace", a.String() + "/32", "via", d.PeerAddr.String(), "dev", d.HostIface},
			{"ip", "neigh", "replace", "proxy", a.String(), "dev", d.PublicIface},
		} {
			if err := m.run.Run(ctx, argv); err != nil {
				return fmt.Errorf("%w: install %s: %w", ErrDedicatedEgressUnavailable, a, err)
			}
		}
	}
	if err := m.renderAgentDedicatedTable(ctx, d, pairs); err != nil {
		return fmt.Errorf("%w: %w", ErrDedicatedEgressUnavailable, err)
	}
	for _, a := range sortedAddrs(s.dedicatedInstalled) {
		if !want[a] {
			m.removeAgentDedicatedAddr(ctx, d, a)
		}
	}
	s.dedicatedInstalled = want
	return nil
}

// renderAgentDedicatedTable replaces vmmd's table in the gateway namespace:
// each session's forwarded traffic leaves from its dedicated address,
// ahead of the gateway's own source NAT (srcnat - 1). A source not in the
// map ends the rule, and the gateway's table maps it as before.
func (m *Manager) renderAgentDedicatedTable(ctx context.Context, d *AgentDedicatedEgress, pairs map[netip.Addr]netip.Addr) error {
	runner, ok := m.run.(InputRunner)
	if !ok {
		return errors.New("dedicated egress needs an nft batch runner")
	}
	return runner.RunInput(ctx, []string{"ip", "netns", "exec", d.Netns, "nft", "-f", "-"}, []byte(netns.AgentDedicatedTableScript(d.PeerIface, pairs)))
}

// removeAgentDedicatedAddr takes one address off the host and out of the
// namespace. Each step is best effort: a missing piece is already gone.
func (m *Manager) removeAgentDedicatedAddr(ctx context.Context, d *AgentDedicatedEgress, a netip.Addr) {
	for _, argv := range [][]string{
		{"ip", "neigh", "del", "proxy", a.String(), "dev", d.PublicIface},
		{"ip", "route", "del", a.String() + "/32", "dev", d.HostIface},
		{"ip", "-n", d.Netns, "addr", "del", a.String() + "/32", "dev", d.PeerIface},
	} {
		if err := m.run.Run(ctx, argv); err != nil && m.log != nil {
			m.log.Debug("fcvm: dedicated egress removal step failed", "addr", a.String(), "argv", strings.Join(argv, " "), "err", err)
		}
	}
}

// CleanupAgentDedicatedEgress removes the dedicated addresses a previous
// vmmd left: agent sessions die with it, so none is in use at startup.
func (m *Manager) CleanupAgentDedicatedEgress(ctx context.Context) error {
	cfg := m.agentEgress.cfg
	if cfg == nil || cfg.Dedicated == nil {
		return nil
	}
	if m.captureRunner == nil {
		return errors.New("fcvm: dedicated egress cleanup needs an address probe")
	}
	d := cfg.Dedicated
	raw, err := m.captureRunner.RunCapture(ctx, []string{"ip", "-n", d.Netns, "-4", "-o", "addr", "show", "dev", d.PeerIface})
	if err != nil {
		return fmt.Errorf("fcvm: list dedicated egress addresses: %w", err)
	}
	for _, a := range labeledHostAddrs(raw, d.label()) {
		m.removeAgentDedicatedAddr(ctx, d, a)
	}
	return m.syncAgentDedicatedEgress(ctx)
}

// labeledHostAddrs are the /32 IPv4 addresses `ip -o addr show` lists with
// label.
func labeledHostAddrs(out []byte, label string) []netip.Addr {
	var addrs []netip.Addr
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if !slices.Contains(fields, label) {
			continue
		}
		for i, f := range fields {
			if f == "inet" && i+1 < len(fields) {
				if p, err := netip.ParsePrefix(fields[i+1]); err == nil && p.Addr().Is4() && p.Bits() == 32 {
					addrs = append(addrs, p.Addr())
				}
			}
		}
	}
	return addrs
}

func sortedAddrs(set map[netip.Addr]bool) []netip.Addr {
	out := make([]netip.Addr, 0, len(set))
	for a := range set {
		out = append(out, a)
	}
	slices.SortFunc(out, netip.Addr.Compare)
	return out
}
