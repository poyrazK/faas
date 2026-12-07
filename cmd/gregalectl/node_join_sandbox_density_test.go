package main

// adr: 20261205174347 §5 — sandbox squeeze-and-compress on freeze reaches
// every compute node's restarted vmmd on each rollout, on for the fleet
// because apps and sandbox sessions share compute nodes.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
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
	// An older vmmd does not look in the sandbox slice (ADR-20261205174347
	// amendment 2): it stays off until every rollback target reads it.
	if vars["vmmd_sandbox_cpu_slice"] != false {
		t.Fatalf("vmmd_sandbox_cpu_slice = %v, want false until every rollback target reads the slice", vars["vmmd_sandbox_cpu_slice"])
	}
}
