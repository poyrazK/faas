package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectEnvironmentBackupCoverageCLI(t *testing.T) {
	item := api.ProjectEnvironmentBackupCoverageItem{
		Project: "shop", ProjectID: uuid.NewString(), Environment: "production", EnvironmentID: uuid.NewString(),
		Status: api.BackupCoverageUnknown, Reason: "evaluation_failed", PolicyRevision: 3, Workloads: []api.ProjectEnvironmentBackupWorkload{},
	}
	item.FollowUp = item.CheckFollowUp("north-team")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/north-team/projects/environments/backup-coverage" ||
			r.URL.Query().Get("limit") != "1" || r.URL.Query().Get("cursor") != "previous" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		page := api.ProjectEnvironmentBackupCoveragePage{
			Items: []api.ProjectEnvironmentBackupCoverageItem{item}, ObservedAt: time.Now().UTC(), CoverageComplete: true, NextCursor: "next",
		}
		page.Summarize()
		_ = json.NewEncoder(w).Encode(page)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-key")
	var out, errOut bytes.Buffer
	oldOut, oldErr, oldJSON, oldOrg := osStdout, osStderr, jsonOutput, projectOrganization
	osStdout, osStderr, jsonOutput, projectOrganization = &out, &errOut, true, "north-team"
	t.Cleanup(func() { osStdout, osStderr, jsonOutput, projectOrganization = oldOut, oldErr, oldJSON, oldOrg })
	if code := cmdProjectsEnvironments([]string{"backup-coverage", "--limit", "1", "--cursor", "previous"}); code != 0 {
		t.Fatalf("list coverage exit = %d, stderr = %s", code, &errOut)
	}
	var page api.ProjectEnvironmentBackupCoveragePage
	if err := json.Unmarshal(out.Bytes(), &page); err != nil || !page.CoverageComplete || page.NextCursor != "next" ||
		page.Counts[api.BackupCoverageUnknown] != 1 || len(page.Items) != 1 || page.Items[0].Reason != item.Reason {
		t.Fatalf("coverage lost its status, reason, or cursor: %s (%v)", &out, err)
	}
}
