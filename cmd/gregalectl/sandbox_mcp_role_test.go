package main

import (
	"strings"
	"testing"
)

// TestSandboxMCPSwitchIsOneSetting: apid admits a session's MCP servers and
// outboundd serves them, so one setting turns both on or off.
func TestSandboxMCPSwitchIsOneSetting(t *testing.T) {
	if vars := readRepoFile(t, "deploy", "ansible", "group_vars", "control_plane", "sandbox_sessions.yml"); !strings.Contains(vars, "\nfaas_sandbox_mcp: false\n") {
		t.Error("group_vars/control_plane/sandbox_sessions.yml does not set faas_sandbox_mcp: false")
	}
	const want = "Environment=FAAS_SANDBOX_MCP={{ (faas_environment == 'production' and (faas_sandbox_mcp | default(false) | bool)) | ternary('1', '0') }}"
	for _, name := range []string{"98-faas-outboundd-agent-tools.conf.j2", "zz-faas-environment.conf.j2"} {
		if n := strings.Count(readRepoFile(t, "deploy", "ansible", "roles", "control_plane_service", "templates", name), "\n"+want+"\n"); n != 1 {
			t.Errorf("%s sets the switch %d times, want once", name, n)
		}
	}
	// A compute node's vmmd opens the port with a setting of its own.
	if vars := readRepoFile(t, "deploy", "ansible", "roles", "vmmd_service", "defaults", "main.yml"); !strings.Contains(vars, "\nvmmd_sandbox_mcp: false\n") {
		t.Error("vmmd_service defaults do not set vmmd_sandbox_mcp: false")
	}
	const node = "Environment=FAAS_SANDBOX_MCP={{ '1' if (vmmd_sandbox_mcp | bool) else '0' }}"
	if !strings.Contains(readRepoFile(t, "deploy", "ansible", "roles", "vmmd_service", "templates", "99-faas-adoption.conf.j2"), "\n"+node+"\n") {
		t.Error("vmmd's drop-in does not set the switch")
	}
	// node_join writes a later drop-in of the same settings.
	copyArgs, _ := nodeJoinTask(t, "Install the vmmd restart adoption switches")["ansible.builtin.copy"].(map[string]any)
	joined, _ := copyArgs["content"].(string)
	if !strings.Contains(joined, "Environment=FAAS_SANDBOX_MCP={{ '1' if (vmmd_sandbox_mcp | default(false) | bool) else '0' }}\n") {
		t.Error("node_join does not set the switch")
	}
}
