package daemonunitspec

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// adr: 20261117185346 amendment 2026-12-29 — production-us 2026-12-29:
// node_join installed rc.425 but never restarted faas-agentproxyd, which kept
// serving rc.420, and the running-binary check did not cover it. The proxy
// rolls before vmmd, which registers its sessions with it, and the check
// covers every daemon node_join restarts or hands over.
func TestNodeJoinRestartsAndVerifiesEveryReleaseDaemon(t *testing.T) {
	ansible := filepath.Join(repoRoot(t), "deploy", "ansible")
	var plays []struct {
		Tasks []map[string]any `yaml:"tasks"`
	}
	readYAML(t, filepath.Join(ansible, "node_join.yml"), &plays)
	const (
		roll    = "Roll the node's agent egress proxy onto the installed release"
		handOff = "Hand the app edge over to the installed release"
		restart = "Enable and restart the compute-only daemon set"
		relogin = "Restart the app edge onto its changed database login"
		verify  = "Require active compute daemons to execute the installed release"
	)
	tasks, order := map[string]map[string]any{}, []string{}
	for _, play := range plays {
		for _, task := range flattenTasks(play.Tasks) {
			switch name, _ := task["name"].(string); name {
			case roll, handOff, restart, relogin, verify:
				tasks[name] = task
				order = append(order, name)
			}
		}
	}
	if got, want := strings.Join(order, "\n"), strings.Join([]string{roll, handOff, restart, relogin, verify}, "\n"); got != want {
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

	// ADR-1343 amendment 2026-12-29: the edge owns ports 443 and 80. A
	// no-drain release hands it over instead of restarting it, unless its
	// database login changed, which only a restart applies.
	if got, want := fmt.Sprint(tasks[handOff]["ansible.builtin.command"]), "/usr/local/sbin/faas-reload-or-restart faas-gatewayd-public-edge.service gatewayd-public"; got != want {
		t.Errorf("edge hand-off command = %q, want %q", got, want)
	}
	if got, want := fmt.Sprint(tasks[handOff]["when"]), "[faas_edge_on_compute_nodes | default(false) | bool faas_join_skip_drain | bool not (faas_join_app_edge_login_changed | bool)]"; got != want {
		t.Errorf("edge hand-off runs when %s, want %s", got, want)
	}
	if got, want := fmt.Sprint(tasks[relogin]["when"]), "faas_join_app_edge_login_changed | bool"; got != want {
		t.Errorf("edge restart runs when %s, want %s", got, want)
	}

	checked, _ := tasks[verify]["loop"].(string)
	restarted, _ := tasks[restart]["loop"].([]any)
	if len(restarted) == 0 {
		t.Fatalf("%q has no loop", restart)
	}
	if slices.Contains(restarted, any("faas-gatewayd-public-edge.service")) {
		t.Errorf("%q restarts the edge, which refuses clients on 443 and 80", restart)
	}
	if script := fmt.Sprint(tasks[verify]["ansible.builtin.shell"]); !strings.Contains(script, "{'gatewayd-public-edge': 'gatewayd-public'}[item] | default(item)") {
		t.Errorf("%q does not know the edge's binary: %s", verify, script)
	}
	for _, u := range append(restarted, "faas-agentproxyd.service", "faas-gatewayd-public-edge.service") {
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
