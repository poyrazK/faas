package main

// adr: 20261110210000 slice 3i — vmmd opens sealed request header values
// through secretd on the named compute nodes only, and only where the node
// has a secretd target, so consumer credentials (ADR-20261206150000) reach
// the app without failing any other host's converge.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestVMMDEdgeHeaderSecretsSwitch(t *testing.T) {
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
	// The role keeps it off unless a host turns it on.
	if on, _ := readVars(t, "roles", "vmmd_service", "defaults", "main.yml")["faas_vmmd_edge_header_secrets"].(bool); on {
		t.Fatal("vmmd_service turns faas_vmmd_edge_header_secrets on by default")
	}
	fleet := readVars(t, "group_vars", "compute_nodes", "vmmd_edge_header_secrets.yml")
	nodes, _ := fleet["vmmd_edge_header_secrets_nodes"].([]any)
	if len(nodes) == 0 {
		t.Fatal("vmmd_edge_header_secrets_nodes names no node")
	}
	for _, n := range nodes {
		if s, _ := n.(string); !strings.HasSuffix(s, ".faas") {
			t.Errorf("node %v is not a canonical database node name", n)
		}
	}
	// A value opens on a peer only under the owner's grant, and any compute
	// node can own an app: every node with a secretd target grants.
	grants, _ := readVars(t, "group_vars", "compute_nodes", "schedd_secretd_grants.yml")["faas_schedd_secretd_grants"].(string)
	if grants != "{{ faas_secretd_target | default('') | length > 0 }}" {
		t.Errorf("faas_schedd_secretd_grants = %q, want it on wherever faas_secretd_target is set", grants)
	}
	on, _ := fleet["faas_vmmd_edge_header_secrets"].(string)
	for _, want := range []string{"in vmmd_edge_header_secrets_nodes", "faas_secretd_target | default('') | length > 0"} {
		if !strings.Contains(on, want) {
			t.Errorf("faas_vmmd_edge_header_secrets = %q, want it to contain %q", on, want)
		}
	}
}
