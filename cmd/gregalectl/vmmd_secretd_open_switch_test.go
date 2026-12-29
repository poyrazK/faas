package main

// adr: 20261110210000 slice 3c-1 — vmmd opens app secrets through secretd on
// the named compute nodes only, and the account-binding settings the role
// requires with it move together, so a listed node converges and every other
// node keeps the role defaults.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestVMMDSecretdOpenSwitch(t *testing.T) {
	t.Parallel()
	readVars := func(t *testing.T, path ...string) map[string]any {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(append([]string{"..", "..", "deploy", "ansible"}, path...)...))
		if err != nil {
			t.Fatal(err)
		}
		var vars map[string]any
		if err := yaml.Unmarshal(raw, &vars); err != nil {
			t.Fatal(err)
		}
		return vars
	}
	// The roles keep it off unless a host turns it on.
	if on, _ := readVars(t, "roles", "vmmd_service", "defaults", "main.yml")["faas_vmmd_secretd_open"].(bool); on {
		t.Fatal("vmmd_service turns faas_vmmd_secretd_open on by default")
	}
	fleet := readVars(t, "group_vars", "compute_nodes", "vmmd_secretd_open.yml")
	nodes, _ := fleet["vmmd_secretd_open_nodes"].([]any)
	if len(nodes) == 0 {
		t.Fatal("vmmd_secretd_open_nodes names no node")
	}
	for _, n := range nodes {
		if s, _ := n.(string); !strings.HasSuffix(s, ".faas") {
			t.Errorf("node %v is not a canonical database node name", n)
		}
	}
	for name, wants := range map[string][]string{
		"vmmd_secretd_open_here": {"in vmmd_secretd_open_nodes", "faas_secretd_target | default('') | length > 0"},
		// The seal_domains role refuses binding_required without
		// binding=account and its readers verified.
		"faas_seal_domain_runtime_binding":                  {"'account' if (vmmd_secretd_open_here | bool) and (faas_seal_domain_runtime_binding_readers_verified | bool) else 'off'"},
		"faas_seal_domain_runtime_binding_readers_verified": {"vmmd_secretd_open_here | bool"},
		"faas_seal_domain_runtime_binding_required": {"vmmd_secretd_open_here | bool",
			"faas_seal_domain_runtime_binding == 'account'"},
		// An override that turns a binding setting off turns opening off too,
		// instead of failing the vmmd_service assert.
		"faas_vmmd_secretd_open": {"vmmd_secretd_open_here | bool", "and (faas_seal_domain_runtime_binding_required | bool)"},
	} {
		got, _ := fleet[name].(string)
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("%s = %q, want it to contain %q", name, got, want)
			}
		}
	}
}
