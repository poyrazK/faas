package daemonunitspec

// adr: 20261117185346 — agentproxyd runs as faas-agentproxyd, which is not in
// the faas group. Hosts keep /etc/faas at 0750 root:faas, so a blocklist
// under /etc/faas cannot be opened and the proxy exits at start (rc.409 on
// bhs-2: "open /etc/faas/agentproxyd/blocklist.txt: permission denied").
// Both gateway roles keep the proxy's config in a directory of its own
// outside /etc/faas and point the unit at the file they install.

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestAgentProxydBlocklistReadableByItsUser(t *testing.T) {
	flag := regexp.MustCompile(`-blocklist (\S+)`)
	roles := filepath.Join("..", "..", "deploy", "ansible", "roles")
	for _, role := range []string{"agent_egress_gateway", "agent_egress_node_gateway"} {
		t.Run(role, func(t *testing.T) {
			tasks := flattenRoleTasks("tasks/agentproxyd.yml", loadYAMLList(t, filepath.Join(roles, role, "tasks", "agentproxyd.yml")))
			var blocklist map[string]any
			dirs := map[string]map[string]any{}
			for _, task := range tasks {
				if args, ok := task.body["ansible.builtin.copy"].(map[string]any); ok {
					if dest, _ := args["dest"].(string); strings.HasSuffix(dest, "/blocklist.txt") {
						blocklist = args
					}
				}
				if args, ok := task.body["ansible.builtin.file"].(map[string]any); ok && args["state"] == "directory" {
					if p, _ := args["path"].(string); p != "" {
						dirs[p] = args
					}
				}
			}
			if blocklist == nil {
				t.Fatal("tasks/agentproxyd.yml installs no blocklist.txt")
			}
			dest := blocklist["dest"].(string)
			if dest == "/etc/faas" || strings.HasPrefix(dest, "/etc/faas/") {
				t.Errorf("blocklist %s sits under /etc/faas (0750 root:faas), which faas-agentproxyd cannot enter", dest)
			}
			if blocklist["group"] != "faas-agentproxyd" || blocklist["mode"] != "0640" {
				t.Errorf("blocklist %s: group %v mode %v, want faas-agentproxyd 0640", dest, blocklist["group"], blocklist["mode"])
			}
			dir, ok := dirs[path.Dir(dest)]
			if !ok {
				t.Fatalf("the role does not create %s, the blocklist's directory", path.Dir(dest))
			}
			if dir["group"] != "faas-agentproxyd" || dir["mode"] != "0750" {
				t.Errorf("%s: group %v mode %v, want faas-agentproxyd 0750", path.Dir(dest), dir["group"], dir["mode"])
			}
			unit, err := os.ReadFile(filepath.Join(roles, role, "templates", "faas-agentproxyd.service.j2"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(unit), "\nUser=faas-agentproxyd\n") {
				t.Error("faas-agentproxyd.service.j2 no longer runs as faas-agentproxyd; revisit this test")
			}
			m := flag.FindStringSubmatch(string(unit))
			if m == nil || m[1] != dest {
				t.Errorf("unit -blocklist = %v, want the installed %s", m, dest)
			}
		})
	}
}
