package daemonunitspec

// adr: 20261117185346 amendment N6 — the control plane scrapes a node-placed
// agentproxyd through a relay on the host: the node's firewall opens the
// relay port to the control plane only while the node runs the gateway with
// its proxy, and the role installs the relay with the proxy and removes it
// with the gateway.

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAgentNodeGatewayMetricsRelayFirewall(t *testing.T) {
	if err := exec.Command("python3", "-c", "import jinja2").Run(); err != nil {
		t.Skip("python3 with jinja2 required for template rendering")
	}
	template := filepath.Join("..", "..", "deploy", "ansible", "roles", "nftables", "templates", "policy_nftables.conf.j2")
	script := `import pathlib, sys
from jinja2 import Environment
print(Environment(trim_blocks=True).from_string(pathlib.Path(sys.argv[1]).read_text()).render(
    public_iface="eth0", masquerade_cidr="10.100.0.0/16", ansible_default_ipv4={"interface": "eth0"},
    faas_control_plane_allowed_cidrs=["10.20.0.1/32"], faas_control_plane_allowed_ports=[9104],
    faas_agent_egress_node_gateway=sys.argv[2], faas_agentproxyd_enabled=sys.argv[3]), end="")
`
	want := `ip saddr 10.20.0.1/32 tcp dport 9473 accept comment "faas node agentproxyd metrics relay from control (ADR-20261117185346 N6)"`
	for _, tc := range []struct{ gateway, proxy string }{{"true", "true"}, {"true", "false"}, {"false", "true"}, {"false", "false"}} {
		out, err := exec.Command("python3", "-c", script, template, tc.gateway, tc.proxy).CombinedOutput()
		if err != nil {
			t.Fatalf("render: %v: %s", err, out)
		}
		if got, wantIt := strings.Contains(string(out), want), tc.gateway == "true" && tc.proxy == "true"; got != wantIt {
			t.Errorf("gateway %s proxy %s: relay rule present = %t, want %t", tc.gateway, tc.proxy, got, wantIt)
		}
	}
	if AgentProxydNodeMetricsPort != "9473" {
		t.Errorf("AgentProxydNodeMetricsPort = %s, but the firewall and role default open 9473", AgentProxydNodeMetricsPort)
	}
}

func TestAgentNodeGatewayInstallsAndRemovesMetricsRelay(t *testing.T) {
	role := filepath.Join("..", "..", "deploy", "ansible", "roles", "agent_egress_node_gateway")
	proxy := flattenRoleTasks("tasks/agentproxyd.yml", loadYAMLList(t, filepath.Join(role, "tasks", "agentproxyd.yml")))
	var installed []string
	started := false
	for _, task := range proxy {
		if args, ok := task.body["ansible.builtin.template"].(map[string]any); ok && args["dest"] == "/etc/systemd/system/{{ item }}" {
			installed = loopItems(task.body)
		}
		if args, ok := task.body["ansible.builtin.systemd_service"].(map[string]any); ok && args["name"] == "faas-agentgw-metrics.socket" && args["enabled"] == true {
			started = true
		}
	}
	if !slices.Equal(installed, []string{"faas-agentgw-metrics.socket", "faas-agentgw-metrics.service"}) || !started {
		t.Errorf("agentproxyd.yml must install (%v) and enable the metrics relay socket (%t)", installed, started)
	}
	main := flattenRoleTasks("tasks/main.yml", loadYAMLList(t, filepath.Join(role, "tasks", "main.yml")))
	for _, name := range []string{
		"agent_egress_node_gateway — stop the proxy, tunnel, firewall and namespace",
		"agent_egress_node_gateway — remove the units and config",
		"agent_egress_node_gateway — stop agentproxyd and its metrics relay while the proxy is off",
	} {
		found := false
		for _, task := range main {
			if task.body["name"] != name {
				continue
			}
			found = true
			items := strings.Join(loopItems(task.body), " ")
			if !strings.Contains(items, "faas-agentgw-metrics.socket") || !strings.Contains(items, "faas-agentgw-metrics.service") {
				t.Errorf("%q leaves the metrics relay behind: %s", name, items)
			}
		}
		if !found {
			t.Errorf("task %q is missing", name)
		}
	}
	socket, err := os.ReadFile(filepath.Join(role, "templates", "faas-agentgw-metrics.socket.j2"))
	if err != nil || !strings.Contains(string(socket), "ListenStream={{ faas_agentproxyd_node_metrics_port }}") {
		t.Errorf("relay socket does not listen on faas_agentproxyd_node_metrics_port: %v", err)
	}
}
