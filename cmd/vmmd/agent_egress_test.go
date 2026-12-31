// adr: 20261117185346 §3 — vmmd's agent tunnel comes from the egress
// drop-in, and an incomplete one refuses to start.
package main

import (
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

func TestAgentEgressConfigFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cfg, err := agentEgressConfigFromEnv(env(map[string]string{"FAAS_AGENT_EGRESS_IFACE": "wg-agent", "FAAS_AGENT_EGRESS_SLICE": "10.78.8.0/22"}))
	if err != nil || cfg.Iface != "wg-agent" || cfg.Slice.String() != "10.78.8.0/22" || cfg.Table != 51821 || cfg.HandshakeMaxAge != 180*time.Second {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
	if cfg.Proxy != nil {
		t.Fatal("no FAAS_AGENT_EGRESS_PROXY_URL still set a proxy")
	}
	cfg, err = agentEgressConfigFromEnv(env(map[string]string{"FAAS_AGENT_EGRESS_IFACE": "wg-agent", "FAAS_AGENT_EGRESS_SLICE": "10.78.8.0/22",
		"FAAS_AGENT_EGRESS_PROXY_URL": "http://10.78.0.1:15081"}))
	if err != nil || cfg.Proxy == nil || cfg.ProxyRenewEvery != 100*time.Second {
		t.Fatalf("with proxy: cfg = %+v, %v", cfg, err)
	}
	for _, bad := range []map[string]string{
		{},
		{"FAAS_AGENT_EGRESS_IFACE": "wg-agent"},
		{"FAAS_AGENT_EGRESS_SLICE": "10.78.8.0/22"},
		{"FAAS_AGENT_EGRESS_IFACE": "wg agent", "FAAS_AGENT_EGRESS_SLICE": "10.78.8.0/22"},
		{"FAAS_AGENT_EGRESS_IFACE": "wg-agent", "FAAS_AGENT_EGRESS_SLICE": "not-a-cidr"},
		{"FAAS_AGENT_EGRESS_IFACE": "wg-agent", "FAAS_AGENT_EGRESS_SLICE": "10.78.8.0/22", "FAAS_AGENT_EGRESS_PROXY_URL": "https://gw.example:15081"},
		{"FAAS_AGENT_EGRESS_IFACE": "wg-agent", "FAAS_AGENT_EGRESS_SLICE": "10.78.8.0/22", "FAAS_AGENT_EGRESS_PROXY_URL": "http://10.78.0.1"},
	} {
		if _, err := agentEgressConfigFromEnv(env(bad)); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

// adr: 20261117185346 amendment 2026-12-06 — a node-placed agent gateway's
// uplink comes as an interface and a private prefix, together or not at all,
// and reaches the runtime host policy.
func TestAgentGatewayUplink(t *testing.T) {
	for _, tc := range []struct {
		iface, cidr string
		ok          bool
	}{
		{"", "", true},
		{"agwup-h", "10.79.255.5/30", true},
		{"agwup-h", "", false},
		{"", "10.79.255.5/30", false},
		{"agwup-h", "198.51.100.0/30", false},
		{"agwup-h", "nope", false},
		{"bad iface!", "10.79.255.5/30", false},
	} {
		if err := validateAgentGatewayUplink(tc.iface, tc.cidr); (err == nil) != tc.ok {
			t.Errorf("validateAgentGatewayUplink(%q, %q) = %v, want ok=%t", tc.iface, tc.cidr, err, tc.ok)
		}
	}
	policy := runtimeHostPolicy(ComputeNodeConfig{AgentGatewayUplinkIface: "agwup-h", AgentGatewayUplinkCIDR: "10.79.255.5/30"},
		netip.MustParsePrefix("10.100.0.0/16"), false)
	if u := policy.AgentGatewayUplink; u == nil || u.Iface != "agwup-h" || u.Prefix.String() != "10.79.255.4/30" {
		t.Fatalf("AgentGatewayUplink = %+v", u)
	}
	if runtimeHostPolicy(ComputeNodeConfig{}, netip.MustParsePrefix("10.100.0.0/16"), false).AgentGatewayUplink != nil {
		t.Fatal("no uplink configured, yet the policy carries one")
	}
}

// adr: 20261213134629 amendment 2026-12-18 G1–G2 — FAAS_AGENT_EGRESS_IPV6
// turns the tunnel's IPv6 on, and the uplink's IPv6 link is a ULA prefix
// that needs the uplink interface and reaches the runtime host policy.
func TestAgentEgressIPv6FromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	base := map[string]string{"FAAS_AGENT_EGRESS_IFACE": "wg-agent", "FAAS_AGENT_EGRESS_SLICE": "10.78.8.0/22"}
	if cfg, err := agentEgressConfigFromEnv(env(base)); err != nil || cfg.IPv6 {
		t.Fatalf("IPv6 on without the switch: %+v, %v", cfg, err)
	}
	base["FAAS_AGENT_EGRESS_IPV6"] = "1"
	if cfg, err := agentEgressConfigFromEnv(env(base)); err != nil || !cfg.IPv6 {
		t.Fatalf("IPv6 off with the switch: %+v, %v", cfg, err)
	}
	for _, tc := range []struct {
		iface, cidr string
		ok          bool
	}{
		{"", "", true},
		{"agwup-h", "", true},
		{"agwup-h", "fd64:fa02::a4f:ff05/126", true},
		{"", "fd64:fa02::a4f:ff05/126", false},
		{"agwup-h", "2001:db8::5/126", false},
		{"agwup-h", "10.79.255.5/30", false},
		{"agwup-h", "nope", false},
	} {
		if err := validateAgentGatewayUplink6(tc.iface, tc.cidr); (err == nil) != tc.ok {
			t.Errorf("validateAgentGatewayUplink6(%q, %q) = %v, want ok=%t", tc.iface, tc.cidr, err, tc.ok)
		}
	}
	policy := runtimeHostPolicy(ComputeNodeConfig{AgentGatewayUplinkIface: "agwup-h", AgentGatewayUplinkCIDR: "10.79.255.5/30",
		AgentGatewayUplinkCIDR6: "fd64:fa02::a4f:ff05/126"}, netip.MustParsePrefix("10.100.0.0/16"), false)
	if u := policy.AgentGatewayUplink; u == nil || u.Prefix6.String() != "fd64:fa02::a4f:ff04/126" {
		t.Fatalf("AgentGatewayUplink = %+v", u)
	}
}

// adr: 20261230090000 — only a node with its own gateway, proxy and entry
// address gives each sandbox an edge address.
func TestWithAgentEdge(t *testing.T) {
	edges := []netip.Addr{netip.MustParseAddr("51.1.1.1")}
	for name, tc := range map[string]struct {
		proxy     bool
		dedicated *fcvm.AgentDedicatedEgress
		edges     []netip.Addr
		want      bool
	}{
		"node gateway":       {true, &fcvm.AgentDedicatedEgress{}, edges, true},
		"no proxy":           {false, &fcvm.AgentDedicatedEgress{}, edges, false},
		"gateway elsewhere":  {true, nil, edges, false},
		"private entry":      {true, &fcvm.AgentDedicatedEgress{}, []netip.Addr{netip.MustParseAddr("172.31.5.10")}, false},
		"no entry addresses": {true, &fcvm.AgentDedicatedEgress{}, nil, false},
	} {
		cfg := fcvm.AgentEgressConfig{Dedicated: tc.dedicated}
		client := &agentproxy.Client{}
		if tc.proxy {
			cfg.Proxy = client
		}
		withAgentEdge(&cfg, tc.edges)
		routed := cfg.Dedicated != nil && cfg.Dedicated.EdgeSources.IsValid()
		if routed != tc.want || (len(client.EdgeAddrs) > 0) != tc.want {
			t.Errorf("%s: routed %t, announced %v", name, routed, client.EdgeAddrs)
		}
	}
}
