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
}
