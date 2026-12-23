package daemonunitspec

// adr: 20261117185346 §3 — faas_agent_egress_gateway (from
// egress.agent_gateway.sessions) renders vmmd's FAAS_AGENT_EGRESS_GATEWAY in
// the egress drop-in, and only inside the agent tunnel block.

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentGatewaySessionsSwitchStandardJinja(t *testing.T) {
	if err := exec.Command("python3", "-c", "import jinja2").Run(); err != nil {
		t.Skip("python3 with jinja2 required for template rendering")
	}
	tmpl := filepath.Join("..", "..", "deploy", "ansible", "roles", "vmmd_service", "templates", "99-faas-egress.conf.j2")
	script := `import json, pathlib, sys
from jinja2 import Environment
env = Environment(trim_blocks=True)
print(env.from_string(pathlib.Path(sys.argv[1]).read_text()).render(**json.loads(sys.argv[2])), end="")
`
	tunnel := map[string]any{"faas_agent_egress_iface": "wg-agent", "faas_agent_egress_node_slice": "10.78.8.0/22",
		"faas_agent_egress_proxy_url": "http://10.78.0.1:15081"}
	for _, tc := range []struct {
		name string
		vars map[string]any
		want bool
	}{
		{"on", map[string]any{"faas_agent_egress_gateway": true}, true},
		{"off", map[string]any{"faas_agent_egress_gateway": false}, false},
		{"unset", map[string]any{}, false},
		{"no tunnel", map[string]any{"faas_agent_egress_gateway": true, "faas_agent_egress_iface": ""}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vars := map[string]any{"ansible_managed": "managed", "ansible_default_ipv4": map[string]string{"interface": "eth0"}}
			for k, v := range tunnel {
				vars[k] = v
			}
			for k, v := range tc.vars {
				vars[k] = v
			}
			raw, err := json.Marshal(vars)
			if err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("python3", "-c", script, tmpl, string(raw)).CombinedOutput()
			if err != nil {
				t.Fatalf("render: %v: %s", err, out)
			}
			if got := strings.Contains(string(out), `Environment="FAAS_AGENT_EGRESS_GATEWAY=1"`); got != tc.want {
				t.Errorf("switch rendered = %t, want %t:\n%s", got, tc.want, out)
			}
		})
	}
}
