package daemonunitspec

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The daily renewal runs main's playbook on hosts that run a release, without
// the operator variables a rollout passes. It entered signd_service and
// secretd_service through main.yml, so a run could install main's units and
// drop-ins, remove one the operator had switched on, and restart apid. It may
// only issue and install certificates; units and drop-ins belong to a release.
// adr: 20261110210000 — secretd's leaves renew without the rest of its role.
func TestPKIRenewalChangesOnlyCertificates(t *testing.T) {
	ansible := filepath.Join(repoRoot(t), "deploy", "ansible")
	includes := renewalRoleIncludes(t, filepath.Join(ansible, "pki_renew.yml"))
	if len(includes) < 9 {
		t.Fatalf("found %d certificate roles in pki_renew.yml, want at least 9: %v", len(includes), includes)
	}
	for _, include := range includes {
		if include.role == "fleet_verify" { // reads health, changes nothing
			continue
		}
		path := filepath.Join(ansible, "roles", include.role, "tasks", include.file)
		issues := false
		for _, task := range flattenRoleTasks(path, loadYAMLList(t, path)) {
			name, _ := task.body["name"].(string)
			for module := range task.body {
				switch strings.TrimPrefix(module, "ansible.builtin.") {
				case "template", "user", "group", "systemd", "systemd_service", "include_tasks", "import_tasks", "include_role":
					t.Errorf("%s/%s: %q uses %s; the renewal may only issue and install certificates", include.role, include.file, name, module)
				}
			}
			body, err := yaml.Marshal(task.body)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"/etc/systemd", "/usr/local/sbin"} {
				if strings.Contains(string(body), forbidden) {
					t.Errorf("%s/%s: %q touches %s, which a release owns", include.role, include.file, name, forbidden)
				}
			}
			issues = issues || strings.Contains(string(body), "issue-feature")
		}
		if !issues {
			t.Errorf("%s/%s issues no feature leaf, so the renewal does not renew it", include.role, include.file)
		}
	}
}

// Every release converges these roles through main.yml, which must still issue
// the leaf the renewal's file issues.
func TestCertificateTasksRunOnConvergeToo(t *testing.T) {
	roles := filepath.Join(repoRoot(t), "deploy", "ansible", "roles")
	for _, tc := range []struct{ role, from, file, gate string }{
		{"signd_service", "main.yml", "pki.yml", "faas_signd_listen | length > 0"},
		{"secretd_service", "main.yml", "pki.yml", "faas_secretd_listen | length > 0"},
		{"agentd_service", "main.yml", "pki.yml", "faas_agentd_schedd_target is match('tcp://')"},
		{"control_plane_service", "outbound_relay.yml", "outbound_relay_pki.yml", "faas_outboundd_relay_listen is match('tcp://')"},
	} {
		path := filepath.Join(roles, tc.role, "tasks", tc.from)
		found := false
		for _, task := range flattenRoleTasks(path, loadYAMLList(t, path)) {
			if task.body["ansible.builtin.include_tasks"] == tc.file {
				found = true
				if when := fmt.Sprint(task.body["when"]); !strings.Contains(when, tc.gate) {
					t.Errorf("%s/%s includes %s when %q, want %q", tc.role, tc.from, tc.file, when, tc.gate)
				}
			}
		}
		if !found {
			t.Errorf("%s/%s does not include %s", tc.role, tc.from, tc.file)
		}
	}
}

// A feature-leaf play failed every day from 2026-12-23 while each host's
// status still recorded a success, so no alert fired. Only the last play, which
// a failed run never reaches, stamps the success time, on every renewed host.
func TestPKIRenewalStampsSuccessAfterTheLastLeaf(t *testing.T) {
	path := filepath.Join(repoRoot(t), "deploy", "ansible", "pki_renew.yml")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const stamp = "'last_success_unix': ansible_date_time.epoch"
	if got := strings.Count(string(body), stamp); got != 1 {
		t.Fatalf("pki_renew.yml stamps the success time %d times, want once", got)
	}
	plays := loadYAMLList(t, path)
	last, _ := plays[len(plays)-1].(map[string]any)
	raw, err := yaml.Marshal(last)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "ansible_date_time.epoch") || !strings.Contains(string(raw), "status.json") {
		t.Fatalf("the last play is %q, which does not stamp the success time", last["name"])
	}
	const fleet = "control_plane:compute_nodes:database_nodes"
	if last["hosts"] != fleet {
		t.Errorf("the success time is stamped on %v, want every renewed host (%s)", last["hosts"], fleet)
	}
}

type renewalInclude struct{ role, file string }

func renewalRoleIncludes(t *testing.T, path string) []renewalInclude {
	t.Helper()
	var out []renewalInclude
	for _, item := range loadYAMLList(t, path) {
		play, _ := item.(map[string]any)
		tasks, _ := play["tasks"].([]any)
		for _, task := range flattenRoleTasks(path, tasks) {
			include, ok := task.body["ansible.builtin.include_role"].(map[string]any)
			if !ok {
				continue
			}
			role, _ := include["name"].(string)
			file, _ := include["tasks_from"].(string)
			if file == "" {
				file = "main.yml"
			}
			out = append(out, renewalInclude{role: role, file: file})
		}
	}
	return out
}

// A daemon reads its secretd client leaf at start only, so the renewal of the
// leaves restarts each daemon that has one, or it keeps an expired leaf.
// adr: 20261226200000 §6 — agentd has one too.
func TestSecretdLeafRenewalRestartsItsUsers(t *testing.T) {
	role := filepath.Join(repoRoot(t), "deploy", "ansible", "roles", "secretd_service")
	notified := map[string]bool{}
	for _, task := range flattenRoleTasks(filepath.Join(role, "tasks", "pki.yml"), loadYAMLList(t, filepath.Join(role, "tasks", "pki.yml"))) {
		if topics, ok := task.body["notify"].([]any); ok {
			for _, topic := range topics {
				notified[fmt.Sprint(topic)] = true
			}
		}
	}
	handlers, err := os.ReadFile(filepath.Join(role, "handlers", "main.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for unit, topic := range map[string]string{
		"faas-secretd.service": "restart faas-secretd",
		"faas-apid.service":    "restart faas-apid postgres verifier",
		"faas-agentd.service":  "restart faas-agentd run secrets",
	} {
		if !notified[topic] {
			t.Errorf("a renewed leaf does not notify %q", topic)
		}
		restarts := false
		for _, handler := range strings.Split(string(handlers), "\n- name: ") {
			restarts = restarts || strings.Contains(handler, unit) && strings.Contains(handler, "restart") && strings.Contains(handler, "listen: "+topic)
		}
		if !restarts {
			t.Errorf("no handler of %q restarts %s", topic, unit)
		}
	}
}
