package daemonunitspec

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

// ADR-20261205174347 amendment 2: vmmd writes the sandbox slice's steady
// weight back after a start and sizes its startup weight as a plan
// sub-slice's, so the systemd unit and the role default must hold the same
// numbers as pkg/api.
func TestSandboxSliceWeightsMatchAPI(t *testing.T) {
	roleDir := filepath.Join(repoRoot(t), "deploy", "ansible", "roles", "systemd_slices")
	var content string
	for _, task := range flattenRoleTasks("tasks/main.yml", loadYAMLList(t, filepath.Join(roleDir, "tasks", "main.yml"))) {
		if name, _ := task.body["name"].(string); name == "systemd_slices — write faas-tenant-sandbox.slice (sandbox sessions)" {
			args, _ := task.body["ansible.builtin.copy"].(map[string]any)
			content, _ = args["content"].(string)
		}
	}
	if want := fmt.Sprintf("\nCPUWeight=%d\n", api.SandboxSliceCPUWeight); !strings.Contains(content, want) {
		t.Errorf("faas-tenant-sandbox.slice must set %q (api.SandboxSliceCPUWeight):\n%s", strings.TrimSpace(want), content)
	}

	raw, err := os.ReadFile(filepath.Join(roleDir, "defaults", "main.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var defaults map[string]any
	if err := yaml.Unmarshal(raw, &defaults); err != nil {
		t.Fatal(err)
	}
	if got := defaults["faas_tenant_plan_slice_cpu_weight"]; got != api.TenantPlanSliceCPUWeight {
		t.Errorf("faas_tenant_plan_slice_cpu_weight = %v, want api.TenantPlanSliceCPUWeight (%d)", got, api.TenantPlanSliceCPUWeight)
	}
}
