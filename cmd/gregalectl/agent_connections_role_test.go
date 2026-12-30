package main

import (
	"regexp"
	"strings"
	"testing"
)

// TestAgentConnectionsSwitchIsOneReviewedSetting: outboundd holds the grants
// and apid takes the policy and serves the sign-in pages, so one setting turns
// both on or off. Every converge writes both values, so a setting made by hand
// does not outlive a deploy.
func TestAgentConnectionsSwitchIsOneReviewedSetting(t *testing.T) {
	vars := readRepoFile(t, "deploy", "ansible", "group_vars", "control_plane", "agent_runs.yml")
	if !regexp.MustCompile(`(?m)^faas_agent_connections: (true|false)$`).MatchString(vars) {
		t.Error("group_vars/control_plane/agent_runs.yml does not set faas_agent_connections")
	}
	const want = "Environment=FAAS_OUTBOUND_AGENT_CONNECTIONS={{ (faas_environment == 'production' and (faas_agent_connections | default(false) | bool)) | ternary('1', '0') }}"
	for _, name := range []string{"98-faas-outboundd-agent-tools.conf.j2", "zz-faas-environment.conf.j2"} {
		if n := strings.Count(readRepoFile(t, "deploy", "ansible", "roles", "control_plane_service", "templates", name), "\n"+want+"\n"); n != 1 {
			t.Errorf("%s sets the switch %d times, want once", name, n)
		}
	}
}
