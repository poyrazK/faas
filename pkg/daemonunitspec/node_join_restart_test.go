package daemonunitspec

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// adr: 20261117185346 §4 — production-us 2026-12-29: node_join installed
// rc.425 but never restarted faas-agentproxyd, which kept serving rc.420, and
// the running-binary check did not cover it. The proxy restarts and listens
// before vmmd, which registers its sessions with it, and the check covers
// every daemon node_join restarts.
func TestNodeJoinRestartsAndVerifiesEveryReleaseDaemon(t *testing.T) {
	var plays []struct {
		Tasks []map[string]any `yaml:"tasks"`
	}
	readYAML(t, filepath.Join(repoRoot(t), "deploy", "ansible", "node_join.yml"), &plays)
	const (
		proxyRestart = "Restart the node's agent egress proxy onto the installed release"
		proxyWait    = "Wait for the agent egress proxy's registration listener before vmmd starts"
		restart      = "Enable and restart the compute-only daemon set"
		verify       = "Require active compute daemons to execute the installed release"
	)
	tasks, order := map[string]map[string]any{}, []string{}
	for _, play := range plays {
		for _, task := range flattenTasks(play.Tasks) {
			name, _ := task["name"].(string)
			switch name {
			case proxyRestart, proxyWait, restart, verify:
				tasks[name] = task
				order = append(order, name)
			}
		}
	}
	if got, want := strings.Join(order, "\n"), strings.Join([]string{proxyRestart, proxyWait, restart, verify}, "\n"); got != want {
		t.Fatalf("node_join restart order:\n%s\nwant:\n%s", got, want)
	}

	unit, _ := tasks[proxyRestart]["ansible.builtin.systemd"].(map[string]any)
	if unit["name"] != "faas-agentproxyd.service" || unit["state"] != "restarted" {
		t.Errorf("proxy restart task = %v", unit)
	}
	for _, name := range []string{proxyRestart, proxyWait} {
		when := fmt.Sprint(tasks[name]["when"])
		for _, flag := range []string{"faas_agent_egress_node_gateway", "faas_agentproxyd_enabled"} {
			if !strings.Contains(when, flag) {
				t.Errorf("%q must run only where %s is on; when: %s", name, flag, when)
			}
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
