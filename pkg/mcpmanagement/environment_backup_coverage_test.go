package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvironmentBackupCoverageConsentCounts(t *testing.T) {
	now := time.Now().UTC()
	projectID, alpha, outside := uuid.NewString(), uuid.NewString(), uuid.NewString()
	allowed := api.ProjectEnvironmentBackupCoverageItem{
		Project: "shop", ProjectID: projectID, Environment: "staging", EnvironmentID: uuid.NewString(),
		Status: api.BackupCoverageUnmonitored, Reason: "backup_policy_disabled",
		Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "alpha", AppID: alpha}},
	}
	allowed.FollowUp = allowed.CheckFollowUp("")
	hidden := api.ProjectEnvironmentBackupCoverageItem{
		Project: "shop", ProjectID: projectID, Environment: "production", EnvironmentID: uuid.NewString(),
		PolicyRevision: 1, Status: api.BackupCoverageUnknown, Reason: "evaluation_failed",
		Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "other", AppID: outside}},
	}
	hidden.FollowUp = hidden.CheckFollowUp("")
	selectors := []string{allowed.EnvironmentID, hidden.EnvironmentID}
	slices.Sort(selectors)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/projects/environments/backup-coverage" ||
			!slices.Equal(r.URL.Query()["environment_id"], selectors) {
			t.Errorf("coverage fetch escaped named consent: %s %s", r.Method, r.URL)
		}
		page := api.ProjectEnvironmentBackupCoveragePage{Items: []api.ProjectEnvironmentBackupCoverageItem{allowed, hidden},
			ObservedAt: now, CoverageComplete: true, NextCursor: "next"}
		page.Summarize()
		_ = json.NewEncoder(w).Encode(page)
	}))
	t.Cleanup(server.Close)
	opts := environmentTestOptions(server, false)
	opts.AllowedApps = map[string]string{"alpha": alpha}
	opts.Environments.Named = map[string]EnvironmentGrant{
		"shop/staging": {Project: "shop", ProjectID: projectID, Environment: "staging", EnvironmentID: allowed.EnvironmentID,
			Apps: map[string]string{"alpha": alpha}},
		"shop/production": {Project: "shop", ProjectID: projectID, Environment: "production", EnvironmentID: hidden.EnvironmentID,
			Apps: map[string]string{"alpha": alpha}},
	}
	opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead}
	session, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
	out := callTool(t, ctx, session, environmentBackupCoverageTool, map[string]any{"limit": 2}, false)
	var items []api.ProjectEnvironmentBackupCoverageItem
	if err := json.Unmarshal(out["items"], &items); err != nil || len(items) != 1 || items[0].EnvironmentID != allowed.EnvironmentID ||
		string(out["counts"]) != `{"unmonitored":1}` || string(out["coverage_complete"]) != "false" || string(out["next_cursor"]) != `"next"` {
		t.Fatalf("coverage or counts included an unconsented workload: %v", out)
	}
}
