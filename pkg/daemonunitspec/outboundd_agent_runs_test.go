package daemonunitspec

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Production started agent runs on rc.387 while outboundd still refused their
// model calls and served no tools: only a hand edit of outboundd.toml turned
// that half on, and nobody made it (found on rc.421, 2026-12-24). A host whose
// schedd starts runs must also answer them.
func TestOutbounddServesAgentRunsWhereScheddStartsThem(t *testing.T) {
	if err := exec.Command("python3", "-c", "import jinja2").Run(); err != nil {
		t.Skip("python3 with jinja2 required for drop-in rendering")
	}
	ansible := filepath.Join(repoRoot(t), "deploy", "ansible")
	raw, err := os.ReadFile(filepath.Join(ansible, "group_vars", "control_plane", "agent_runs.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var production map[string]any
	if err := yaml.Unmarshal(raw, &production); err != nil {
		t.Fatal(err)
	}
	if production["faas_schedd_agent_runs"] != true {
		t.Fatal("group_vars/control_plane/agent_runs.yml no longer turns schedd's agent runs on")
	}
	script := `import json, pathlib, sys
from jinja2 import Environment
env = Environment(trim_blocks=True)
env.filters["bool"] = lambda v: str(v).lower() in ("true", "yes", "1", "on")
env.filters["ternary"] = lambda v, yes, no: yes if v else no
print(env.from_string(pathlib.Path(sys.argv[1]).read_text()).render(**json.loads(sys.argv[2])))
`
	template := filepath.Join(ansible, "roles", "control_plane_service", "templates", "98-faas-outboundd-agent-tools.conf.j2")
	for _, tc := range []struct {
		name   string
		values map[string]any
		want   string
	}{
		{name: "production", values: production, want: "FAAS_OUTBOUNDD_AGENT_RUNS=1"},
		{name: "runs off keeps the TOML", values: map[string]any{"faas_schedd_agent_runs": false}, want: "FAAS_OUTBOUNDD_AGENT_RUNS="},
		{name: "unset keeps the TOML", values: map[string]any{}, want: "FAAS_OUTBOUNDD_AGENT_RUNS="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]any{"faas_environment": "production"}
			for k, v := range tc.values {
				values[k] = v
			}
			encoded, err := json.Marshal(values)
			if err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("python3", "-c", script, template, string(encoded)).CombinedOutput()
			if err != nil {
				t.Fatalf("render: %v: %s", err, out)
			}
			if !strings.Contains(string(out), "\nEnvironment="+tc.want+"\n") {
				t.Fatalf("drop-in lacks %q:\n%s", tc.want, out)
			}
		})
	}
}
