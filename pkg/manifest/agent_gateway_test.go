// adr: 20261117185346 §1–§2 — the agent egress gateway's manifest contract:
// its own listener, key, tunnel and public addresses, and one tunnel slice
// per compute node.
package manifest

import (
	"net/netip"
	"strings"
	"testing"
)

const testAgentGatewayKey = "dGhpcyBpcyBhIHRlc3Qga2V5IGZvciB0aGUgYWdlbnQ="

func TestAgentEgressGatewayValidate(t *testing.T) {
	tenant := &TenantEgressGateway{Endpoint: "gw.example.net:51820", PublicKey: testGatewayKey, TunnelCIDR: "10.66.0.0/24"}
	ok := AgentEgressGateway{Endpoint: "gw.example.net:51821", PublicKey: testAgentGatewayKey, TunnelCIDR: "10.78.0.0/16",
		Addresses: []string{"198.51.100.7", "198.51.100.8"}}
	if errs := ok.validate("203.0.113.0/24", tenant); len(errs) != 0 {
		t.Fatalf("valid gateway rejected: %v", errs)
	}
	for _, tc := range []struct {
		name, field string
		mutate      func(*AgentEgressGateway)
		overlay     string
	}{
		{"no port", "endpoint", func(g *AgentEgressGateway) { g.Endpoint = "gw.example.net" }, ""},
		{"tenant listener", "endpoint", func(g *AgentEgressGateway) { g.Endpoint = tenant.Endpoint }, ""},
		{"bad key", "public_key", func(g *AgentEgressGateway) { g.PublicKey = "not-a-key" }, ""},
		{"tenant key", "public_key", func(g *AgentEgressGateway) { g.PublicKey = tenant.PublicKey }, ""},
		{"public tunnel", "tunnel_cidr", func(g *AgentEgressGateway) { g.TunnelCIDR = "203.0.113.0/24" }, ""},
		{"tunnel too small", "tunnel_cidr", func(g *AgentEgressGateway) { g.TunnelCIDR = "10.78.0.0/26" }, ""},
		{"bridge overlap", "tunnel_cidr", func(g *AgentEgressGateway) { g.TunnelCIDR = "10.100.0.0/16" }, ""},
		{"tenant tunnel overlap", "tunnel_cidr", func(g *AgentEgressGateway) { g.TunnelCIDR = "10.66.0.0/16" }, ""},
		{"overlay overlap", "tunnel_cidr", func(*AgentEgressGateway) {}, "10.78.4.0/24"},
		{"one slice", "node_prefix", func(g *AgentEgressGateway) { g.NodePrefix = 16 }, ""},
		{"slice too small", "node_prefix", func(g *AgentEgressGateway) { g.NodePrefix = 30 }, ""},
		{"no addresses", "addresses", func(g *AgentEgressGateway) { g.Addresses = nil }, ""},
		{"private address", "addresses[0]", func(g *AgentEgressGateway) { g.Addresses = []string{"10.1.2.3"} }, ""},
		{"v6 address", "addresses[0]", func(g *AgentEgressGateway) { g.Addresses = []string{"2001:db8::1"} }, ""},
		{"listed twice", "addresses[1]", func(g *AgentEgressGateway) { g.Addresses = []string{"198.51.100.7", "198.51.100.7"} }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := ok
			tc.mutate(&g)
			errs := g.validate(tc.overlay, tenant)
			if len(errs) == 0 || !strings.Contains(errs.Error(), "egress.agent_gateway."+tc.field) {
				t.Fatalf("errs = %v, want a %s error", errs, tc.field)
			}
		})
	}
	var absent *AgentEgressGateway
	if errs := absent.validate("", nil); errs != nil {
		t.Fatalf("absent gateway = %v", errs)
	}
}

func TestAgentNodeSlice(t *testing.T) {
	for _, tc := range []struct {
		cidr        string
		prefix      int
		node        string
		slice, addr string
	}{
		{"10.78.0.0/16", 22, "fsn-1", "10.78.4.0/22", "10.78.4.1"},
		{"10.78.0.0/16", 22, "fsn-3.faas", "10.78.12.0/22", "10.78.12.1"},
		{"10.78.0.0/16", 22, "fsn-63", "10.78.252.0/22", "10.78.252.1"},
		{"10.78.0.0/16", 24, "fsn-2", "10.78.2.0/24", "10.78.2.1"},
	} {
		slice, addr, err := AgentNodeSlice(tc.cidr, tc.prefix, tc.node)
		if err != nil || slice.String() != tc.slice || addr.String() != tc.addr {
			t.Errorf("AgentNodeSlice(%s, /%d, %s) = %v %v, %v; want %s %s", tc.cidr, tc.prefix, tc.node, slice, addr, err, tc.slice, tc.addr)
		}
	}
	for _, bad := range []struct {
		cidr   string
		prefix int
		node   string
	}{
		{"10.78.0.0/16", 22, "fsn-0"},  // slice 0 is the gateway's
		{"10.78.0.0/16", 22, "fsn-64"}, // past the last slice
		{"10.78.0.0/16", 22, "gateway"},
		{"10.78.0.0/16", 16, "fsn-1"},
		{"fd00::/64", 80, "fsn-1"},
	} {
		if _, _, err := AgentNodeSlice(bad.cidr, bad.prefix, bad.node); err == nil {
			t.Errorf("AgentNodeSlice(%s, /%d, %s) accepted", bad.cidr, bad.prefix, bad.node)
		}
	}
	if gw, err := AgentGatewayAddress("10.78.0.0/16"); err != nil || gw.String() != "10.78.0.1/16" {
		t.Errorf("AgentGatewayAddress = %v, %v", gw, err)
	}
}

// adr: 20261117185346 amendment 2026-12-06 — a gateway placed on a compute
// host names that host and none of a gateway host's fields.
func TestAgentEgressGatewayValidateNode(t *testing.T) {
	ok := AgentEgressGateway{TunnelCIDR: "10.78.0.0/16", Proxy: true, Node: "fsn-2"}
	if errs := ok.validate("203.0.113.0/24", nil); len(errs) != 0 {
		t.Fatalf("valid node-placed gateway rejected: %v", errs)
	}
	if got := ok.ClientEndpoint(); got != "10.79.255.2:51821" {
		t.Errorf("ClientEndpoint = %q", got)
	}
	for _, tc := range []struct {
		name, field string
		mutate      func(*AgentEgressGateway)
		overlay     string
	}{
		{"endpoint", "endpoint", func(g *AgentEgressGateway) { g.Endpoint = "gw.example.net:51821" }, ""},
		{"public key", "public_key", func(g *AgentEgressGateway) { g.PublicKey = testAgentGatewayKey }, ""},
		{"ssh host", "ssh_host", func(g *AgentEgressGateway) { g.SSHHost = "gw.example.net" }, ""},
		{"addresses", "addresses", func(g *AgentEgressGateway) { g.Addresses = []string{"198.51.100.7"} }, ""},
		{"no slice", "node", func(g *AgentEgressGateway) { g.Node = "gateway" }, ""},
		{"links overlap the tunnel", "node", func(g *AgentEgressGateway) { g.TunnelCIDR = "10.79.0.0/16" }, ""},
		{"links overlap the overlay", "node", func(*AgentEgressGateway) {}, "10.79.255.0/24"},
		{"edge addresses overlap the overlay", "node", func(*AgentEgressGateway) {}, "10.79.250.0/24"},
		{"tunnel still checked", "tunnel_cidr", func(g *AgentEgressGateway) { g.TunnelCIDR = "10.100.0.0/16" }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := ok
			tc.mutate(&g)
			errs := g.validate(tc.overlay, nil)
			if len(errs) == 0 || !strings.Contains(errs.Error(), "egress.agent_gateway."+tc.field) {
				t.Fatalf("errs = %v, want a %s error", errs, tc.field)
			}
		})
	}
}

// adr: 20261117185346 amendment 2026-12-06 N5 — per_node places a gateway
// on every compute host and excludes node.
func TestAgentEgressGatewayValidatePerNode(t *testing.T) {
	g := AgentEgressGateway{TunnelCIDR: "10.78.0.0/16", Proxy: true, PerNode: true}
	if errs := g.validate("203.0.113.0/24", nil); len(errs) != 0 {
		t.Fatalf("valid per-node gateway rejected: %v", errs)
	}
	if !g.NodePlaced() || !g.PlacedOn("fsn-2") || !g.PlacedOn("fsn-3.faas") {
		t.Fatal("a per-node gateway is not placed on every host")
	}
	if got := g.ClientEndpoint(); got != "10.79.255.2:51821" {
		t.Errorf("ClientEndpoint = %q", got)
	}
	both := g
	both.Node = "fsn-2"
	if errs := both.validate("", nil); len(errs) == 0 || !strings.Contains(errs.Error(), "egress.agent_gateway.per_node") {
		t.Fatalf("node with per_node: errs = %v", errs)
	}
	named := AgentEgressGateway{TunnelCIDR: "10.78.0.0/16", Node: "fsn-2"}
	if !named.PlacedOn("fsn-2.faas", "fsn-2") || named.PlacedOn("fsn-3", "fsn-3.faas") {
		t.Fatal("a named node gateway is placed on the wrong hosts")
	}
}

// adr: 20261213134629 amendment 2026-12-18 G1 — IPv6 through the agent
// gateway needs a node-placed gateway and the fleet's tenant IPv6.
func TestAgentEgressGatewayValidateIPv6(t *testing.T) {
	node := &AgentEgressGateway{TunnelCIDR: "10.78.0.0/16", PerNode: true, IPv6: true}
	if errs := node.validateIPv6(true, nil); len(errs) != 0 {
		t.Fatalf("valid ipv6 rejected: %v", errs)
	}
	host := &AgentEgressGateway{Endpoint: "gw.example.net:51821", PublicKey: testAgentGatewayKey, TunnelCIDR: "10.78.0.0/16",
		Addresses: []string{"198.51.100.7"}, IPv6: true}
	tenant := &TenantEgressGateway{Endpoint: "gw.example.net:51820", PublicKey: testGatewayKey, TunnelCIDR: "10.66.0.0/24"}
	for name, errs := range map[string]Errors{
		"gateway host":   host.validateIPv6(true, nil),
		"no tenant ipv6": node.validateIPv6(false, nil),
		"tenant gateway": node.validateIPv6(true, tenant),
	} {
		if len(errs) == 0 || !strings.Contains(errs.Error(), "egress.agent_gateway.ipv6") {
			t.Errorf("%s: %v", name, errs)
		}
	}
	off := &AgentEgressGateway{TunnelCIDR: "10.78.0.0/16", PerNode: true}
	if errs := off.validateIPv6(false, nil); errs != nil {
		t.Fatalf("ipv6 off: %v", errs)
	}
	if a := MapIPv4(AgentTunnelIPv6Prefix, netip.MustParseAddr("10.78.4.1")); a != netip.MustParseAddr("fd64:fa01::a4e:401") {
		t.Fatalf("MapIPv4 = %s", a)
	}
	if p := MapIPv4Prefix(AgentUplinkIPv6Prefix, netip.MustParsePrefix("10.79.255.4/30")); p != netip.MustParsePrefix("fd64:fa02::a4f:ff04/126") {
		t.Fatalf("MapIPv4Prefix = %s", p)
	}
}
