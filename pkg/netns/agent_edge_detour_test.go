// adr: 20261230090000 — an agent VM's calls to the edges' entry addresses take
// the agent tunnel, and only agentproxyd reaches the local edge for it.
package netns

import (
	"net/netip"
	"strings"
	"testing"
)

func detourPolicy(peers ...string) HostPolicy {
	p := DefaultHostPolicy
	p.AgentEgressIface = "wg-agent"
	p.AgentEgressRules = []AgentEgressRule{{PerVMHostIP: netip.MustParseAddr("10.100.0.9"), AgentIP: netip.MustParseAddr("10.78.8.2")}}
	p.AgentGatewayUplink = &LocalUplink{Iface: "agwup-h", Prefix: netip.MustParsePrefix("10.79.255.5/30")}
	p.PublicEntryAddrs = []netip.Addr{netip.MustParseAddr("51.1.1.1")}
	for _, a := range peers {
		p.PeerEntryAddrs = append(p.PeerEntryAddrs, netip.MustParseAddr(a))
	}
	return p
}

func TestHostPolicyAgentEdgeDetour(t *testing.T) {
	const (
		marked  = `iifname "br-tenants" meta mark & 0x20000000 == 0x20000000 `
		closed  = marked + `tcp dport { 80,443 } drop comment "faas agent egress only via the agent tunnel"`
		uplink  = `iifname "agwup-h" ip daddr { 51.1.1.1 } tcp dport { 80,443 } accept comment "faas agent gateway to the local edge"`
		hairpin = `iifname "br-tenants" ip daddr { 51.1.1.2, 51.1.1.3 } tcp dport 443 dnat ip to 51.1.1.1`
	)
	noUplink := detourPolicy("51.1.1.2")
	noUplink.AgentGatewayUplink = nil
	alone := detourPolicy()
	alone.AgentGatewayUplink = nil
	for name, tc := range map[string]struct {
		policy HostPolicy
		want   []string
		absent []string
	}{
		"with peers": {detourPolicy("51.1.1.2", "51.1.1.3"), []string{closed, uplink, hairpin,
			marked + `ip daddr { 51.1.1.1 } tcp dport { 80,443 } dnat ip to 51.1.1.2`,
			marked + `ip daddr { 51.1.1.2, 51.1.1.3 } tcp dport { 80,443 } accept`,
			`iifname "agwup-h" ip daddr { 51.1.1.2, 51.1.1.3 } tcp dport { 80,443 } dnat ip to 51.1.1.1`}, []string{"192.88.99.1"}},
		"one compute node": {detourPolicy(), []string{closed, uplink,
			marked + `ip daddr { 51.1.1.1 } tcp dport { 80,443 } dnat ip to 192.88.99.1`,
			`iifname "agwup-h" ip daddr { 192.88.99.1 } tcp dport { 80,443 } dnat ip to 51.1.1.1`}, nil},
		"gateway on another host": {noUplink, []string{closed,
			marked + `ip daddr { 51.1.1.1 } tcp dport { 80,443 } dnat ip to 51.1.1.2`}, []string{"agwup-h"}},
		// Nothing can carry the call back, so it is refused.
		"no peers and the gateway elsewhere": {alone, []string{closed}, []string{"dnat ip to"}},
	} {
		t.Run(name, func(t *testing.T) {
			out := tc.policy.Render()
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("render missing %q", want)
				}
			}
			for _, absent := range tc.absent {
				if strings.Contains(out, absent) {
					t.Errorf("render has %q", absent)
				}
			}
		})
	}

	out := detourPolicy("51.1.1.2", "51.1.1.3").Render()
	before := func(a, b string) {
		t.Helper()
		if i, j := strings.Index(out, a), strings.Index(out, b); i < 0 || j < 0 || i > j {
			t.Errorf("%q must come before %q", a, b)
		}
	}
	before(closed, `iifname "br-tenants" tcp dport { 80,443 } accept`)
	before(marked+`ip daddr { 51.1.1.2, 51.1.1.3 }`, hairpin)
	before(uplink, `"public entry new connections per source"`)

	// Without an agent VM the ruleset is the one every other node renders.
	idle := detourPolicy("51.1.1.2")
	idle.AgentEgressRules = nil
	if out := idle.Render(); strings.Contains(out, "local edge") || strings.Contains(out, "meta mark") {
		t.Error("the detour rendered without an agent VM")
	}
}

func TestAgentEdgeAddrs(t *testing.T) {
	elsewhere := detourPolicy("51.1.1.2")
	elsewhere.AgentGatewayUplink = nil
	noEntry := detourPolicy()
	noEntry.PublicEntryAddrs = nil
	idle := detourPolicy("51.1.1.2")
	idle.AgentEgressRules = nil
	for name, tc := range map[string]struct {
		policy HostPolicy
		want   string
	}{
		"with a peer":             {detourPolicy("51.1.1.2"), "51.1.1.1, 51.1.1.2"},
		"one compute node":        {detourPolicy(), "51.1.1.1, 192.88.99.1"},
		"before any agent VM":     {idle, "51.1.1.1, 51.1.1.2"},
		"gateway on another host": {elsewhere, ""},
		"no entry address":        {noEntry, ""},
	} {
		if got := joinAddrs(tc.policy.AgentEdgeAddrs()); got != tc.want {
			t.Errorf("%s = %q, want %q", name, got, tc.want)
		}
	}
}
