package daemonunitspec

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// adr: 20261117185346 amendment 2026-12-29 — production-us 2026-12-29:
// node_join installed rc.425 but never restarted faas-agentproxyd, which kept
// serving rc.420, and the running-binary check did not cover it. The proxy
// rolls before vmmd, which registers its sessions with it, and the check
// covers every daemon node_join restarts.
func TestNodeJoinRestartsAndVerifiesEveryReleaseDaemon(t *testing.T) {
	ansible := filepath.Join(repoRoot(t), "deploy", "ansible")
	var plays []struct {
		Tasks []map[string]any `yaml:"tasks"`
	}
	readYAML(t, filepath.Join(ansible, "node_join.yml"), &plays)
	const (
		roll    = "Roll the node's agent egress proxy onto the installed release"
		restart = "Enable and restart the compute-only daemon set"
		verify  = "Require active compute daemons to execute the installed release"
	)
	tasks, order := map[string]map[string]any{}, []string{}
	for _, play := range plays {
		for _, task := range flattenTasks(play.Tasks) {
			switch name, _ := task["name"].(string); name {
			case roll, restart, verify:
				tasks[name] = task
				order = append(order, name)
			}
		}
	}
	if got, want := strings.Join(order, "\n"), strings.Join([]string{roll, restart, verify}, "\n"); got != want {
		t.Fatalf("node_join restart order:\n%s\nwant:\n%s", got, want)
	}

	script, _ := tasks[roll]["ansible.builtin.script"].(map[string]any)
	cmd := strings.Fields(fmt.Sprint(script["cmd"]))
	if len(cmd) == 0 || !strings.HasSuffix(cmd[0], "/faas-agentproxyd-roll") {
		t.Fatalf("proxy roll command = %v", cmd)
	}
	if _, err := os.Stat(filepath.Join(ansible, cmd[0])); err != nil {
		t.Errorf("the roll script is not where node_join runs it from: %v", err)
	}
	when := fmt.Sprint(tasks[roll]["when"])
	for _, flag := range []string{"faas_agent_egress_node_gateway", "faas_agentproxyd_enabled"} {
		if !strings.Contains(when, flag) {
			t.Errorf("the proxy must roll only where %s is on; when: %s", flag, when)
		}
	}

	checked, _ := tasks[verify]["loop"].(string)
	restarted, _ := tasks[restart]["loop"].([]any)
	if len(restarted) == 0 {
		t.Fatalf("%q has no loop", restart)
	}
	for _, u := range append(restarted, "faas-agentproxyd.service") {
		daemon := strings.TrimSuffix(strings.TrimPrefix(u.(string), "faas-"), ".service")
		if !strings.Contains(checked, "'"+daemon+"'") {
			t.Errorf("%s is restarted but %q does not check it: %s", u, verify, checked)
		}
	}
}

// adr: 20261117185346 amendment 2026-12-29 — what the hand-off needs from the
// node's unit. Type=simple keeps an agentproxyd from before it startable.
func TestNodeAgentProxyUnitHandsOff(t *testing.T) {
	unit, err := os.ReadFile(filepath.Join(repoRoot(t), "deploy", "ansible", "roles", "agent_egress_node_gateway", "templates", "faas-agentproxyd.service.j2"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"Type=simple", "NotifyAccess=main", "RuntimeDirectory=faas-agentproxyd", "RuntimeDirectoryMode=0700",
		"ExecReload=" + handoffReload} {
		if !strings.Contains(string(unit), "\n"+line+"\n") {
			t.Errorf("the unit lacks %q", line)
		}
	}
}
