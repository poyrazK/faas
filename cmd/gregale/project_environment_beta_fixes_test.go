package main

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPromoteJSONExitsOneWhenBlocked(t *testing.T) {
	resetJSONOut(t)
	f := authedFakeAPI(t, `{"project_slug":"shop","from_environment":"staging","to_environment":"qa","can_promote":false,"blocking_reasons":["busy"]}`, http.StatusOK)
	var out bytes.Buffer
	previous := osStdout
	osStdout, jsonOutput = &out, true
	t.Cleanup(func() { osStdout = previous })
	if code := cmdProjectsEnvironmentPromote([]string{"shop", "--from", "staging", "--to", "qa", "--yes"}); code != 1 {
		t.Fatalf("a blocked promotion exited %d", code)
	}
	if !strings.Contains(out.String(), "busy") || f.sawMethod != http.MethodGet {
		t.Fatalf("output %s after %s", out.String(), f.sawMethod)
	}
}

func TestPromoteStopsBeforeASkippedReleaseCommand(t *testing.T) {
	resetJSONOut(t)
	f := authedFakeAPI(t, `{"project_slug":"shop","from_environment":"staging","to_environment":"qa","can_promote":true,"promotion_token":"t","skipped_release_commands":["shop-api"]}`, http.StatusOK)
	if code := cmdProjectsEnvironmentPromote([]string{"shop", "--from", "staging", "--to", "qa", "--yes"}); code != 1 || f.sawMethod != http.MethodGet {
		t.Fatalf("exit %d after %s", code, f.sawMethod)
	}
	_ = cmdProjectsEnvironmentPromote([]string{"shop", "--from", "staging", "--to", "qa", "--yes", "--skip-release-command"})
	if f.sawMethod != http.MethodPost || !strings.Contains(string(f.sawBody), `"skip_release_command":true`) {
		t.Fatalf("accepted skip sent %s %s", f.sawMethod, f.sawBody)
	}
}

func TestEnvironmentDeletionPlanOutput(t *testing.T) {
	resource := []api.ProjectEnvironmentDeletionResource{{ID: "1", Name: "orders-copy"}}
	for _, tt := range []struct {
		name, want string
		plan       *api.ProjectEnvironmentDeletionPlan
	}{
		{"older server", "does not list managed data", nil},
		{"branch", "The branch's own copies", &api.ProjectEnvironmentDeletionPlan{BranchCopies: true}},
		{"database", "database  orders-copy", &api.ProjectEnvironmentDeletionPlan{Databases: resource}},
		{"bucket", "bucket    orders-copy", &api.ProjectEnvironmentDeletionPlan{Buckets: resource}},
		{"nothing", "", &api.ProjectEnvironmentDeletionPlan{}},
	} {
		var out bytes.Buffer
		printEnvironmentDeletionPlan(&out, tt.plan)
		if tt.want == "" && out.Len() != 0 || !strings.Contains(out.String(), tt.want) {
			t.Errorf("%s: %q", tt.name, out.String())
		}
	}
}
