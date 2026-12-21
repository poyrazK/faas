package daemonunitspec

// adr: 20261117185346 amendment 2026-12-06 — a compute host that places the
// agent gateway keeps the gateway namespace's uplink, forwarded after the
// deny block and masqueraded, both in the boot policy and across vmmd's
// runtime rebuilds; other hosts render neither.

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentNodeGatewayUplinkStandardJinja(t *testing.T) {
	if err := exec.Command("python3", "-c", "import jinja2").Run(); err != nil {
		t.Skip("python3 with jinja2 required for template rendering")
	}
	roles := filepath.Join("..", "..", "deploy", "ansible", "roles")
	script := `import pathlib, sys
from jinja2 import Environment
on = sys.argv[2]
print(Environment(trim_blocks=True).from_string(pathlib.Path(sys.argv[1]).read_text()).render(
    public_iface="eth0", masquerade_cidr="10.100.0.0/16", ansible_default_ipv4={"interface": "eth0"},
    faas_agent_egress_node_gateway=on, faas_agent_egress_node_uplink_host="10.79.255.5/30",
    faas_agent_egress_node_uplink_network="10.79.255.4/30"), end="")
`
	for _, tc := range []struct {
		template string
		want     []string
	}{
		{filepath.Join(roles, "nftables", "templates", "policy_nftables.conf.j2"), []string{
			`iifname "agwup-h" ip saddr 10.79.255.4/30 oifname "eth0" accept comment "faas agent gateway uplink"`,
			`ip saddr 10.79.255.4/30 oifname "eth0" masquerade`,
		}},
		{filepath.Join(roles, "vmmd_service", "templates", "99-faas-egress.conf.j2"), []string{
			`Environment="FAAS_AGENT_GATEWAY_UPLINK_IFACE=agwup-h"`,
			`Environment="FAAS_AGENT_GATEWAY_UPLINK_CIDR=10.79.255.5/30"`,
			`Environment="FAAS_AGENT_GATEWAY_NETNS=faas-agentgw"`,
			`Environment="FAAS_AGENT_GATEWAY_UPLINK_PEER_IFACE=agwup-g"`,
		}},
	} {
		for _, on := range []string{"true", "false"} {
			t.Run(filepath.Base(tc.template)+"/"+on, func(t *testing.T) {
				out, err := exec.Command("python3", "-c", script, tc.template, on).CombinedOutput()
				if err != nil {
					t.Fatalf("render: %v: %s", err, out)
				}
				body := string(out)
				for _, want := range tc.want {
					if got := strings.Contains(body, want); got != (on == "true") {
						t.Errorf("%q present = %t with the node gateway %s", want, got, on)
					}
				}
				if on == "true" && strings.HasSuffix(tc.template, ".j2") && strings.Contains(tc.template, "nftables") {
					if strings.Index(body, "ip daddr 10.0.0.0/8") > strings.Index(body, tc.want[0]) {
						t.Error("the uplink accept must follow the private-range deny")
					}
				}
			})
		}
	}
}
