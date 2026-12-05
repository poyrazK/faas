package main

// adr: 906 decision 6 — production turns zswap on for named canary compute
// nodes only, never fleet-wide, with a swapfile the nodes' root filesystems
// can hold.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestZswapIsACanaryOnProductionComputeNodes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "group_vars", "compute_nodes", "zswap.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var vars map[string]any
	if err := yaml.Unmarshal(raw, &vars); err != nil {
		t.Fatal(err)
	}
	if enabled, _ := vars["faas_zswap_enabled"].(string); !strings.Contains(enabled, "in faas_zswap_canary_nodes") {
		t.Errorf("faas_zswap_enabled = %v, want it limited to faas_zswap_canary_nodes", vars["faas_zswap_enabled"])
	}
	canary, _ := vars["faas_zswap_canary_nodes"].([]any)
	if len(canary) == 0 {
		t.Errorf("faas_zswap_canary_nodes = %v, want named canary nodes", vars["faas_zswap_canary_nodes"])
	}
	seen := map[string]bool{}
	for _, n := range canary {
		name, _ := n.(string)
		if !strings.HasSuffix(name, ".faas") || seen[name] {
			t.Errorf("faas_zswap_canary_nodes = %v, want distinct canonical node names", canary)
		}
		seen[name] = true
	}
	// Sandbox nodes (ADR-20261205174347 §5.2) get extra slots and pool; a
	// node takes them only as a zswap canary.
	sandbox, ok := vars["faas_zswap_sandbox_nodes"].([]any)
	if !ok {
		t.Errorf("faas_zswap_sandbox_nodes = %v, want a list", vars["faas_zswap_sandbox_nodes"])
	}
	for _, n := range sandbox {
		if name, _ := n.(string); !seen[name] {
			t.Errorf("sandbox node %v is not a zswap canary %v", n, canary)
		}
	}
	for _, key := range []string{"faas_zswap_slots_swapfile_size_mb", "faas_zswap_tenant_max", "faas_zswap_compressor"} {
		if expr, _ := vars[key].(string); !strings.Contains(expr, "in faas_zswap_sandbox_nodes") {
			t.Errorf("%s = %v, want it sized by faas_zswap_sandbox_nodes", key, vars[key])
		}
	}
	// Production compute roots have ~9 GB free; a swapfile cannot be sparse.
	size, _ := vars["faas_zswap_swapfile_size_mb"].(int)
	if size <= 0 || size > 4096 {
		t.Errorf("faas_zswap_swapfile_size_mb = %v, want at most 4096", vars["faas_zswap_swapfile_size_mb"])
	}
}
