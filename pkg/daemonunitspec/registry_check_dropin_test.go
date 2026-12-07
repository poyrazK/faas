package daemonunitspec

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var loadCredentialPath = regexp.MustCompile(`(?m)^LoadCredential=[^:]+:(\S+)$`)

// TestRegistryCheckDropInWaitsForItsLeaf reproduces production on 2026-12-07:
// a converge installed apid's registry-check drop-in on a control plane whose
// binaries predate the registry-check leaf. The drop-in loads that leaf as a
// systemd credential, and a missing credential file stops the unit before it
// runs (243/CREDENTIALS), so the public API was down for 83 minutes. The
// template task must install the drop-in only after a stat finds every
// credential it loads, and the removal task must take it away otherwise.
func TestRegistryCheckDropInWaitsForItsLeaf(t *testing.T) {
	root := repoRoot(t)
	role := filepath.Join(root, "deploy", "ansible", "roles", "secretd_service")
	raw, err := os.ReadFile(filepath.Join(role, "templates", "53-faas-registry-check.conf.j2"))
	if err != nil {
		t.Fatal(err)
	}
	var credentials []string
	for _, m := range loadCredentialPath.FindAllStringSubmatch(string(raw), -1) {
		credentials = append(credentials, m[1])
	}
	if len(credentials) == 0 {
		t.Fatal("53-faas-registry-check.conf.j2 loads no credential; update this test")
	}

	file := filepath.Join(role, "tasks", "main.yml")
	tasks := flattenRoleTasks(file, loadYAMLList(t, file))
	registered := map[string]string{} // register name -> stat path
	var install, remove string
	for _, task := range tasks {
		for _, key := range []string{"ansible.builtin.stat", "stat"} {
			if args, ok := task.body[key].(map[string]any); ok {
				p, _ := args["path"].(string)
				if reg, _ := task.body["register"].(string); reg != "" {
					registered[reg] = p
				}
			}
		}
		when, _ := task.body["when"].(string)
		for _, key := range []string{"ansible.builtin.template", "template"} {
			if args, ok := task.body[key].(map[string]any); ok && args["src"] == "53-faas-registry-check.conf.j2" {
				install = when
			}
		}
		for _, key := range []string{"ansible.builtin.file", "file"} {
			if args, ok := task.body[key].(map[string]any); ok && strings.HasSuffix(asString(args["path"]), "/53-faas-registry-check.conf") && args["state"] == "absent" {
				remove = when
			}
		}
	}
	if install == "" || remove == "" {
		t.Fatalf("registry-check install/remove tasks not found in %s", file)
	}
	for _, credential := range credentials {
		var reg string
		for name, p := range registered {
			if p == credential {
				reg = name
			}
		}
		if reg == "" {
			t.Fatalf("no task stats %s, which the registry-check drop-in loads", credential)
		}
		if !strings.Contains(install, reg+".stat.exists") || strings.Contains(install, "not "+reg+".stat.exists") {
			t.Fatalf("drop-in is installed without requiring %s (when: %q)", credential, install)
		}
		if !strings.Contains(remove, "not "+reg+".stat.exists") {
			t.Fatalf("drop-in is not removed when %s is missing (when: %q)", credential, remove)
		}
	}
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}
