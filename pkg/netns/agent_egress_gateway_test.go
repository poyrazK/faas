// adr: 20261117185346 §2–§3 — an agent VM's traffic is marked, leaves only
// through the agent tunnel after every deny, and takes its own address.
package netns

import (
	"net/netip"
	"strings"
	"testing"
)

func TestHostPolicyAgentEgress(t *testing.T) {
	p := DefaultHostPolicy
	p.TenantEgressIface = "wg-tenant"
	p.AgentEgressIface = "wg-agent"
	p.AgentEgressRules = []AgentEgressRule{{PerVMHostIP: netip.MustParseAddr("10.100.0.9"), AgentIP: netip.MustParseAddr("10.78.8.2"),
		AccountID: "acct", SandboxID: "sb"}}
	out := p.Render()
	mark := `iifname "br-tenants" ip saddr 10.100.0.9 meta mark set meta mark | 0x20000000`
	accept := `iifname "br-tenants" ip saddr 10.100.0.9 oifname "wg-agent" accept`
	drop := `iifname "br-tenants" ip saddr 10.100.0.9 drop comment "faas agent egress only via the agent tunnel"`
	snat := `ip saddr 10.100.0.9 oifname "wg-agent" snat to 10.78.8.2`
	for _, want := range []string{mark, accept, drop, snat,
		`iifname "br-tenants" oifname "wg-agent" tcp flags syn tcp option maxseg size set rt mtu`} {
		if !strings.Contains(out, want) {
			t.Errorf("render missing %q", want)
		}
	}
	at := func(s string) int { return strings.Index(out, s) }
	tenantAccept := `iifname "br-tenants" ip saddr 10.100.0.0/16 oifname "wg-tenant" accept`
	switch {
	case at("\n    tcp dport {") == -1 || at("\n    tcp dport {") > at(accept):
		t.Error("the agent accept must follow the SMTP deny")
	case at(accept) > at(drop) || at(drop) > at(tenantAccept):
		t.Error("the agent accept and drop must precede the tenant accept, accept first")
	case at(snat) > at(`ip saddr 10.100.0.0/16 oifname "wg-tenant" masquerade`):
		t.Error("the agent SNAT must precede the tenant masquerade")
	}
	without := DefaultHostPolicy
	without.TenantEgressIface = "wg-tenant"
	without.AgentEgressIface = "wg-agent"
	if out := without.Render(); strings.Contains(out, "agent_egress_route") || strings.Contains(out, "wg-agent") {
		t.Fatal("no agent VM, yet the render names the agent tunnel")
	}
}

func TestHostPolicyAgentEgressRulesNeedTheInterface(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("rules without an interface rendered")
		}
	}()
	p := DefaultHostPolicy
	p.AgentEgressRules = []AgentEgressRule{{PerVMHostIP: netip.MustParseAddr("10.100.0.9"), AgentIP: netip.MustParseAddr("10.78.8.2")}}
	_ = p.Render()
}

// adr: 20261117185346 amendment 2026-12-06 — a node-placed gateway's uplink
// leaves from the node's address, after the deny block.
func TestHostPolicyAgentGatewayUplink(t *testing.T) {
	p := DefaultHostPolicy
	p.TenantEgressIface = "wg-tenant"
	p.AgentGatewayUplink = &LocalUplink{Iface: "agwup-h", Prefix: netip.MustParsePrefix("10.79.255.5/30")}
	out := p.Render()
	accept := `iifname "agwup-h" ip saddr 10.79.255.4/30 oifname "` + p.PublicIface + `" accept comment "faas agent gateway uplink"`
	masq := `ip saddr 10.79.255.4/30 oifname "` + p.PublicIface + `" masquerade`
	for _, want := range []string{accept, masq} {
		if !strings.Contains(out, want) {
			t.Fatalf("render missing %q", want)
		}
	}
	if strings.Index(out, "ip daddr 10.0.0.0/8") > strings.Index(out, accept) {
		t.Error("the uplink accept must follow the private-range deny")
	}
	if out := DefaultHostPolicy.Render(); strings.Contains(out, "agwup-h") {
		t.Error("no uplink, yet the render names it")
	}
}

// adr: 20261220090000 §5 — a dedicated sandbox egress address routed into the
// gateway's namespace is forwarded out after the deny block and never
// masqueraded; without the uplink nothing renders.
func TestHostPolicyAgentGatewayDedicated(t *testing.T) {
	p := DefaultHostPolicy
	p.AgentGatewayUplink = &LocalUplink{Iface: "agwup-h", Prefix: netip.MustParsePrefix("10.79.255.5/30")}
	p.AgentGatewayDedicated = []netip.Addr{netip.MustParseAddr("203.0.113.40")}
	out := p.Render()
	accept := `iifname "agwup-h" ip saddr 203.0.113.40 oifname "` + p.PublicIface + `" accept comment "faas sandbox dedicated egress"`
	if !strings.Contains(out, accept) {
		t.Fatalf("render missing %q", accept)
	}
	if strings.Index(out, "ip daddr 10.0.0.0/8") > strings.Index(out, accept) {
		t.Error("the dedicated accept must follow the private-range deny")
	}
	if strings.Contains(out, "ip saddr 203.0.113.40 oifname \""+p.PublicIface+"\" masquerade") {
		t.Error("a dedicated address must leave unmasqueraded")
	}
	p.AgentGatewayUplink = nil
	if strings.Contains(p.Render(), "203.0.113.40") {
		t.Error("no uplink, yet the dedicated address renders")
	}
}

// adr: 20261213134629 amendment 2026-12-18 G2 — an agent VM with IPv6 through
// the gateway is marked, kept to the tunnel and source-NATed in IPv6 too, and
// the gateway's IPv6 uplink is forwarded and masqueraded beside the IPv4 one.
func TestHostPolicyAgentEgressIPv6(t *testing.T) {
	p := DefaultHostPolicy
	p.AgentEgressIface = "wg-agent"
	p.MasqueradeCIDR6 = TenantIPv6Prefix.String()
	p.AgentEgressRules = []AgentEgressRule{{PerVMHostIP: netip.MustParseAddr("10.100.0.9"), AgentIP: netip.MustParseAddr("10.78.8.2"),
		PerVMHostIP6: netip.MustParseAddr("fd64:fa00::a64:9"), AgentIP6: netip.MustParseAddr("fd64:fa01::a4e:802"),
		AccountID: "acct", SandboxID: "sb"}}
	p.AgentGatewayUplink = &LocalUplink{Iface: "agwup-h", Prefix: netip.MustParsePrefix("10.79.255.5/30"),
		Prefix6: netip.MustParsePrefix("fd64:fa02::a4f:ff05/126")}
	out := p.Render()
	mark := `iifname "br-tenants" ip6 saddr fd64:fa00::a64:9 meta mark set meta mark | 0x20000000`
	accept := `iifname "br-tenants" ip6 saddr fd64:fa00::a64:9 oifname "wg-agent" accept`
	drop := `iifname "br-tenants" ip6 saddr fd64:fa00::a64:9 drop comment "faas agent egress only via the agent tunnel"`
	snat := `ip6 saddr fd64:fa00::a64:9 oifname "wg-agent" snat ip6 to fd64:fa01::a4e:802`
	upAccept := `iifname "agwup-h" ip6 saddr fd64:fa02::a4f:ff04/126 oifname "` + p.PublicIface + `" accept comment "faas agent gateway uplink"`
	upMasq := `ip6 saddr fd64:fa02::a4f:ff04/126 oifname "` + p.PublicIface + `" masquerade`
	// The gateway namespace resolves the host end of its IPv6 uplink.
	upND := `iifname "agwup-h" icmpv6 type { nd-neighbor-solicit, nd-neighbor-advert } ip6 hoplimit 255 accept comment "faas agent gateway uplink neighbor discovery"`
	for _, want := range []string{mark, accept, drop, snat, upAccept, upMasq, upND} {
		if !strings.Contains(out, want) {
			t.Errorf("render missing %q", want)
		}
	}
	at := func(s string) int { return strings.Index(out, s) }
	if tenant := `iifname "br-tenants" oifname "` + p.PublicIface + `" accept`; at(drop) > at(tenant) || at(accept) > at(drop) {
		t.Error("the agent IPv6 accept and drop must precede the tenant accept, accept first")
	}
	if at("ip6 daddr fc00::/7") > at(accept) {
		t.Error("the agent IPv6 accept must follow the IPv6 deny set")
	}
	if inputDrop := strings.Index(out, "policy drop"); inputDrop < 0 || at(upND) < inputDrop {
		t.Error("the uplink's neighbor discovery accept belongs in the input chain")
	}
	v4uplink := p
	v4uplink.AgentGatewayUplink = &LocalUplink{Iface: "agwup-h", Prefix: netip.MustParsePrefix("10.79.255.5/30")}
	if strings.Contains(v4uplink.Render(), "uplink neighbor discovery") {
		t.Error("an IPv4-only uplink accepted IPv6 neighbor discovery")
	}
	v4only := DefaultHostPolicy
	v4only.AgentEgressIface = "wg-agent"
	v4only.AgentEgressRules = []AgentEgressRule{{PerVMHostIP: netip.MustParseAddr("10.100.0.9"), AgentIP: netip.MustParseAddr("10.78.8.2")}}
	if out := v4only.Render(); strings.Contains(out, "ip6 saddr fd64:fa00::a64:9") {
		t.Fatal("an IPv4-only agent VM rendered IPv6 rules")
	}
	defer func() {
		if recover() == nil {
			t.Fatal("a rule with half its IPv6 addresses rendered")
		}
	}()
	half := v4only
	half.AgentEgressRules = []AgentEgressRule{{PerVMHostIP: netip.MustParseAddr("10.100.0.9"), AgentIP: netip.MustParseAddr("10.78.8.2"),
		PerVMHostIP6: netip.MustParseAddr("fd64:fa00::a64:9")}}
	_ = half.Render()
}
