package main

import (
	"regexp"
	"strings"
	"testing"
)

// TestSandboxJobPullRequestsSwitchIsOneReviewedSetting: apid starts the runs
// and githubd reports them (ADR-20261223224611), so one setting turns both on
// or off, and every converge writes both values.
func TestSandboxJobPullRequestsSwitchIsOneReviewedSetting(t *testing.T) {
	vars := readRepoFile(t, "deploy", "ansible", "group_vars", "control_plane", "sandbox_sessions.yml")
	for _, name := range []string{"faas_sandbox_job_pull_requests", "faas_githubd_automation_events"} {
		if !regexp.MustCompile(`(?m)^` + name + `: (true|false)$`).MatchString(vars) {
			t.Errorf("group_vars/control_plane/sandbox_sessions.yml does not set %s", name)
		}
	}
	const want = "Environment=FAAS_SANDBOX_JOB_PULL_REQUESTS={{ '1' if (faas_sandbox_job_pull_requests | default(false) | bool) else '0' }}"
	for role, name := range map[string]string{
		"control_plane_service": "zz-faas-environment.conf.j2",
		"githubd_service":       "99-faas-github-events.conf.j2",
	} {
		if n := strings.Count(readRepoFile(t, "deploy", "ansible", "roles", role, "templates", name), "\n"+want+"\n"); n != 1 {
			t.Errorf("%s sets the switch %d times, want once", name, n)
		}
	}
}
