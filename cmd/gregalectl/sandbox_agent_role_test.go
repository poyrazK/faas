package main

import (
	"strings"
	"testing"
)

// TestSandboxAgentSwitches: apid admits self-service and outboundd passes it
// on, so one setting turns both on or off; the briefing is apid's alone.
func TestSandboxAgentSwitches(t *testing.T) {
	vars := readRepoFile(t, "deploy", "ansible", "group_vars", "control_plane", "sandbox_sessions.yml")
	for _, tc := range []struct {
		setting, env string
		templates    []string
	}{
		{"faas_sandbox_agent_briefing", "FAAS_SANDBOX_AGENT_BRIEFING", []string{"zz-faas-environment.conf.j2"}},
		{"faas_sandbox_self_service", "FAAS_SANDBOX_SELF_SERVICE", []string{"98-faas-outboundd-agent-tools.conf.j2", "zz-faas-environment.conf.j2"}},
	} {
		if !strings.Contains(vars, "\n"+tc.setting+": false\n") {
			t.Errorf("sandbox_sessions.yml does not set %s: false", tc.setting)
		}
		want := "\nEnvironment=" + tc.env + "={{ (faas_environment == 'production' and (" + tc.setting + " | default(false) | bool)) | ternary('1', '0') }}\n"
		for _, name := range tc.templates {
			if n := strings.Count(readRepoFile(t, "deploy", "ansible", "roles", "control_plane_service", "templates", name), want); n != 1 {
				t.Errorf("%s sets %s %d times, want once", name, tc.env, n)
			}
		}
	}
}
