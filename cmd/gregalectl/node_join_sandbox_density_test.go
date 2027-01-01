package main

// adr: 20261205174347 §5, amendments 1 and 2 — sandbox squeeze-and-compress
// on freeze, the sandbox CPU slice, agent runs and published VM charges reach
// every compute node's restarted vmmd and schedd on each rollout, on for the
// fleet because apps and sandbox sessions share compute nodes.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestNodeJoinRendersTheSandboxDensitySwitch(t *testing.T) {
	task := nodeJoinTask(t, "Install the sandbox density switches")
	copyArgs, ok := task["ansible.builtin.copy"].(map[string]any)
	if !ok || copyArgs["dest"] != "/etc/systemd/system/faas-vmmd.service.d/zz-faas-sandbox-density.conf" {
		t.Fatalf("sandbox density drop-in task = %v", task)
	}
	content, _ := copyArgs["content"].(string)
	want := "Environment=FAAS_SANDBOX_FREEZE_RECLAIM={{ '1' if (vmmd_sandbox_freeze_reclaim | default(false) | bool) else '0' }}"
	if !strings.Contains(content, want) {
		t.Fatalf("drop-in does not render FAAS_SANDBOX_FREEZE_RECLAIM from vmmd_sandbox_freeze_reclaim:\n%s", content)
	}
	wantSlice := "Environment=FAAS_SANDBOX_CPU_SLICE={{ '1' if (vmmd_sandbox_cpu_slice | default(false) | bool) else '0' }}"
	if !strings.Contains(content, wantSlice) {
		t.Fatalf("drop-in does not render FAAS_SANDBOX_CPU_SLICE from vmmd_sandbox_cpu_slice:\n%s", content)
	}
	wantCores := "Environment=FAAS_SANDBOX_CORE_SCHEDULING={{ '1' if (vmmd_sandbox_core_scheduling | default(false) | bool) else '0' }}"
	if !strings.Contains(content, wantCores) {
		t.Fatalf("drop-in does not render FAAS_SANDBOX_CORE_SCHEDULING from vmmd_sandbox_core_scheduling:\n%s", content)
	}
	wantRuns := "Environment=FAAS_VMMD_AGENT_RUNS={{ '1' if (vmmd_agent_runs | default(false) | bool) else '0' }}"
	if !strings.Contains(content, wantRuns) {
		t.Fatalf("drop-in does not render FAAS_VMMD_AGENT_RUNS from vmmd_agent_runs:\n%s", content)
	}
	wantDrop := "Environment=FAAS_SANDBOX_FREEZE_DROP_CACHES={{ '1' if (vmmd_sandbox_freeze_drop_caches | default(false) | bool) else '0' }}"
	if !strings.Contains(content, wantDrop) {
		t.Fatalf("drop-in does not render FAAS_SANDBOX_FREEZE_DROP_CACHES from vmmd_sandbox_freeze_drop_caches:\n%s", content)
	}
	wantPrepared := "Environment=FAAS_PREPARED_SANDBOX_NETWORKS={{ '1' if (vmmd_prepared_sandbox_networks | default(false) | bool) else '0' }}"
	if !strings.Contains(content, wantPrepared) {
		t.Fatalf("drop-in does not render FAAS_PREPARED_SANDBOX_NETWORKS from vmmd_prepared_sandbox_networks:\n%s", content)
	}
	wantPool := "Environment=FAAS_PREPARED_NETWORKS={{ vmmd_prepared_networks | default(4) | int }}"
	if !strings.Contains(content, wantPool) {
		t.Fatalf("drop-in does not render FAAS_PREPARED_NETWORKS from vmmd_prepared_networks:\n%s", content)
	}
	wantWatermark := "Environment=FAAS_SANDBOX_RECLAIM_WATERMARK_PERCENT={{ vmmd_sandbox_reclaim_watermark_percent | default(0) | int }}"
	if !strings.Contains(content, wantWatermark) {
		t.Fatalf("drop-in does not render FAAS_SANDBOX_RECLAIM_WATERMARK_PERCENT from vmmd_sandbox_reclaim_watermark_percent:\n%s", content)
	}
	charge := nodeJoinTask(t, "Install schedd's sandbox measured charge switch")
	chargeArgs, ok := charge["ansible.builtin.copy"].(map[string]any)
	if !ok || chargeArgs["dest"] != "/etc/systemd/system/faas-schedd.service.d/zz-faas-sandbox-charge.conf" {
		t.Fatalf("sandbox measured charge drop-in task = %v", charge)
	}
	wantCharge := "Environment=FAAS_SCHEDD_SANDBOX_MEASURED_CHARGE={{ '1' if (schedd_sandbox_measured_charge | default(false) | bool) else '0' }}"
	if c, _ := chargeArgs["content"].(string); !strings.Contains(c, wantCharge) {
		t.Fatalf("drop-in does not render FAAS_SCHEDD_SANDBOX_MEASURED_CHARGE from schedd_sandbox_measured_charge:\n%s", c)
	}
	playbook := nodeJoinPlaybook(t)
	if strings.Index(playbook, "zz-faas-sandbox-density.conf") > strings.Index(playbook, "- adoption-check") {
		t.Fatal("the sandbox density drop-in is rendered after the adoption check")
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "group_vars", "compute_nodes", "vmmd_sandbox_density.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var vars map[string]any
	if err := yaml.Unmarshal(raw, &vars); err != nil {
		t.Fatalf("parse vmmd_sandbox_density.yml: %v", err)
	}
	if vars["vmmd_sandbox_freeze_reclaim"] != true {
		t.Fatalf("vmmd_sandbox_freeze_reclaim = %v, want true for every compute node", vars["vmmd_sandbox_freeze_reclaim"])
	}
	// Sessions share the pool with apps: one spare for each policy of a plan
	// (app, registries, web), or sessions evict the apps' (ADR-149).
	if want := 3 * len([]api.Plan{api.PlanFree, api.PlanHobby, api.PlanPro, api.PlanScale}); vars["vmmd_prepared_sandbox_networks"] == true &&
		vars["vmmd_prepared_networks"] != want {
		t.Errorf("vmmd_prepared_networks = %v, want %d while sessions share the pool", vars["vmmd_prepared_networks"], want)
	}
	// Amendment 6: on per node, by the owner's word.
	if nodes, _ := vars["vmmd_sandbox_core_scheduling_nodes"].([]any); len(nodes) != 2 || nodes[0] != "bhs-2.faas" || nodes[1] != "bhs-3.faas" {
		t.Errorf("vmmd_sandbox_core_scheduling_nodes = %v, want bhs-2.faas and bhs-3.faas", vars["vmmd_sandbox_core_scheduling_nodes"])
	}
	wantCanary := "{{ (faas_join_database_node | default(faas_node_name | default(''))) in vmmd_sandbox_core_scheduling_nodes }}"
	if vars["vmmd_sandbox_core_scheduling"] != wantCanary {
		t.Errorf("vmmd_sandbox_core_scheduling = %v, want %s", vars["vmmd_sandbox_core_scheduling"], wantCanary)
	}
	// rc.400 is the first release every compute node ran with a vmmd that
	// reads the sandbox slice (ADR-20261205174347 amendment 2), so the
	// releases after it, and their rollback target, all read it.
	for _, k := range []string{"vmmd_sandbox_cpu_slice", "vmmd_agent_runs", "schedd_sandbox_measured_charge"} {
		if vars[k] != true {
			t.Errorf("%s = %v, want true for every compute node", k, vars[k])
		}
	}
}
