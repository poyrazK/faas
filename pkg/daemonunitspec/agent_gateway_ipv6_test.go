package daemonunitspec

// adr: 20261213134629 amendment 2026-12-18 G2–G4 — with
// faas_agent_egress_ipv6 a node-placed gateway's templates carry IPv6: the
// tunnel's mapped addresses and peers, the namespace's IPv6 uplink, the
// gateway's IPv6 rules, agentproxyd's IPv6 listeners, the host's uplink
// forward and masquerade, and vmmd's switch. Without it they render as
// before.

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentGatewayIPv6StandardJinja(t *testing.T) {
	if err := exec.Command("python3", "-c", "import jinja2").Run(); err != nil {
		t.Skip("python3 with jinja2 required for template rendering")
	}
	roles := filepath.Join("..", "..", "deploy", "ansible", "roles")
	script := `import json, pathlib, re, sys
from jinja2 import Environment
env = Environment(trim_blocks=True)
env.filters["regex_replace"] = lambda s, p, r="": re.sub(p, r, s)
env.filters["bool"] = lambda v: str(v).lower() in ("true", "yes", "on", "1")
print(env.from_string(pathlib.Path(sys.argv[1]).read_text()).render(**json.loads(sys.argv[2])), end="")
`
	base := map[string]any{
		"ansible_managed": "managed", "public_iface": "eth0", "masquerade_cidr": "10.100.0.0/16",
		"ansible_default_ipv4": map[string]string{"interface": "eth0"}, "faas_node_name": "fsn-2",
		"faas_agent_egress_iface": "wg-agent", "faas_agent_egress_node_address": "10.78.8.1/32",
		"faas_agent_egress_private_key": "k", "faas_agent_egress_mtu": 1420, "faas_agent_egress_route_table": 51821,
		"faas_agent_egress_gateway_address": "10.78.0.1", "faas_agent_egress_gateway_public_key": "p",
		"faas_agent_egress_gateway_endpoint": "10.79.255.2:51821", "faas_agent_egress_node_slice": "10.78.8.0/22",
		"faas_agent_egress_node_gateway": true, "faas_agent_egress_node_gateway_tunnel_address": "10.78.0.1/16",
		"faas_agent_egress_listen_port": 51821, "faas_agent_egress_node_gateway_private_key": "g",
		"faas_agent_egress_node_client_public_key": "c", "faas_agent_egress_node_netns": "faas-agentgw",
		"faas_agent_egress_node_underlay_iface": "agwul-h", "faas_agent_egress_node_underlay_peer_iface": "agwul-g",
		"faas_agent_egress_node_uplink_iface": "agwup-h", "faas_agent_egress_node_uplink_peer_iface": "agwup-g",
		"faas_agent_egress_node_underlay_host": "10.79.255.1/30", "faas_agent_egress_node_underlay_gateway": "10.79.255.2/30",
		"faas_agent_egress_node_uplink_host": "10.79.255.5/30", "faas_agent_egress_node_uplink_gateway": "10.79.255.6/30",
		"faas_agent_egress_node_uplink_network": "10.79.255.4/30", "faas_agent_egress_tunnel_cidr": "10.78.0.0/16",
		"faas_agent_egress_node_prefix": 22, "faas_agentproxyd_enabled": true, "faas_agentproxyd_http_port": 15080,
		"faas_agentproxyd_tls_port": 15443, "faas_agentproxyd_registration_port": 15081,
		"faas_agent_egress_gateway_public_iface": "agwup-g", "faas_agent_egress_addresses": []string{"10.79.255.6"},
		"faas_agent_egress_tunnel_cidr6": "fd64:fa01::a4e:0/112", "faas_agent_egress_node_slice6": "fd64:fa01::a4e:800/118",
		"faas_agent_egress_node_address6": "fd64:fa01::a4e:801/128", "faas_agent_egress_gateway_address6": "fd64:fa01::a4e:1",
		"faas_agent_egress_node_gateway_tunnel_address6": "fd64:fa01::a4e:1/128",
		"faas_agent_egress_node_uplink_host6":            "fd64:fa02::a4f:ff05/126", "faas_agent_egress_node_uplink_gateway6": "fd64:fa02::a4f:ff06/126",
		"faas_agent_egress_node_uplink_network6": "fd64:fa02::a4f:ff04/126", "faas_agent_egress_address6": "fd64:fa02::a4f:ff06",
	}
	for _, tc := range []struct {
		template string
		want     []string
	}{
		{filepath.Join(roles, "agent_egress_client", "templates", "wg-agent.conf.j2"), []string{
			"Address = 10.78.8.1/32, fd64:fa01::a4e:801/128\n",
			"PostUp = ip -6 route replace default dev %i table 51821\n",
			"PreDown = ip -6 route flush table 51821 || true\n",
			"AllowedIPs = 0.0.0.0/0, ::/0\n",
		}},
		{filepath.Join(roles, "agent_egress_node_gateway", "templates", "gateway.conf.j2"), []string{
			"Address = 10.78.0.1/16, fd64:fa01::a4e:1/128\n",
			"AllowedIPs = 10.78.8.0/22, fd64:fa01::a4e:800/118",
		}},
		{filepath.Join(roles, "agent_egress_node_gateway", "templates", "faas-agentgw-netns.j2"), []string{
			"ip addr replace fd64:fa02::a4f:ff05/126 dev agwup-h nodad\n",
			`ip -n "$ns" addr replace fd64:fa02::a4f:ff06/126 dev agwup-g nodad`,
			`ip -n "$ns" -6 route replace default via fd64:fa02::a4f:ff05 dev agwup-g`,
			"net.ipv6.conf.all.forwarding=1",
		}},
		{filepath.Join(roles, "agent_egress_gateway", "templates", "agent-egress-gw.nft.j2"), []string{
			`iifname "wg-agent" ip6 daddr fd64:fa01::a4e:1 tcp dport { 15080, 15443 } accept`,
			`iifname "wg-agent" ip6 daddr != 2000::/3 counter name "faas_agent_gw_deny_private" drop`,
			`iifname "wg-agent" ip6 daddr { 2002::/16, 2001::/32 } counter name "faas_agent_gw_deny_private" drop`,
			`iifname "wg-agent" ip6 daddr != fd64:fa01::a4e:1 tcp dport 443 redirect to :15443`,
			`ip6 saddr fd64:fa01::a4e:0/112 oifname "agwup-g" snat ip6 to fd64:fa02::a4f:ff06`,
		}},
		{filepath.Join(roles, "agent_egress_node_gateway", "templates", "faas-agentproxyd.service.j2"), []string{
			"Environment=AGENTPROXYD_ADDRESSES6=fd64:fa02::a4f:ff06\n",
			"Environment=AGENTPROXYD_HTTP_LISTEN6=[fd64:fa01::a4e:1]:15080\n",
			"Environment=AGENTPROXYD_TLS_LISTEN6=[fd64:fa01::a4e:1]:15443\n",
		}},
		{filepath.Join(roles, "nftables", "templates", "policy_nftables.conf.j2"), []string{
			`iifname "agwup-h" ip6 saddr fd64:fa02::a4f:ff04/126 oifname "eth0" accept comment "faas agent gateway uplink"`,
			`ip6 saddr fd64:fa02::a4f:ff04/126 oifname "eth0" masquerade`,
			`iifname "agwup-h" icmpv6 type { nd-neighbor-solicit, nd-neighbor-advert } ip6 hoplimit 255 accept comment "agent gateway uplink IPv6 neighbor discovery"`,
		}},
		{filepath.Join(roles, "vmmd_service", "templates", "99-faas-egress.conf.j2"), []string{
			`Environment="FAAS_AGENT_GATEWAY_UPLINK_CIDR6=fd64:fa02::a4f:ff05/126"`,
			`Environment="FAAS_AGENT_EGRESS_IPV6=1"`,
		}},
	} {
		for _, on := range []bool{true, false} {
			t.Run(filepath.Base(tc.template)+"/"+map[bool]string{true: "ipv6", false: "ipv4"}[on], func(t *testing.T) {
				vars := map[string]any{}
				for k, v := range base {
					vars[k] = v
				}
				vars["faas_agent_egress_ipv6"] = on
				raw, err := json.Marshal(vars)
				if err != nil {
					t.Fatal(err)
				}
				out, err := exec.Command("python3", "-c", script, tc.template, string(raw)).CombinedOutput()
				if err != nil {
					t.Fatalf("render: %v: %s", err, out)
				}
				body := string(out)
				for _, want := range tc.want {
					if got := strings.Contains(body, want); got != on {
						t.Errorf("%q present = %t with IPv6 %t:\n%s", want, got, on, body)
					}
				}
				if !on && (strings.Contains(body, "fd64:fa01") || strings.Contains(body, "fd64:fa02")) {
					t.Errorf("IPv4-only render names the IPv6 tunnel or uplink:\n%s", body)
				}
			})
		}
	}
}
