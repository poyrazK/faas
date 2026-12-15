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

func TestEnvironmentBackupAlertConsent(t *testing.T) {
	now := time.Now().UTC()
	appID := uuid.NewString()
	row := api.ProjectEnvironmentBackupAlertItem{
		Project: "shop", ProjectID: uuid.NewString(), Environment: "production", EnvironmentID: uuid.NewString(),
		Status: "warning", EvaluatedAt: now, FreshUntil: now.Add(time.Minute),
		Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "alpha", AppID: appID}},
	}
	row.FollowUp = row.CheckFollowUp("")
	row.FollowUp.Code = "plan_at_risk_backup_refresh_batch"
	row.FollowUp.CommandArgs = []string{"gregale", "environment", "backup-refresh", "plan", "shop", "production", "--include-at-risk", "--json"}
	row.FollowUp.MCPTool = planEnvironmentBackupBatchTool
	row.FollowUp.MCPArgs.IncludeAtRisk = true
	check := row.CheckFollowUp("")
	row.BackupCheckFollowUp = &check
	databaseID := uuid.NewString()
	start, completion := now.Add(30*time.Second), now.Add(2*time.Minute)
	row.CompletionForecasts = []api.ProjectEnvironmentBackupAlertForecast{{
		DatabaseID: databaseID, DatabaseName: "orders", FreshUntil: row.FreshUntil, NextRunAt: start, VerifyAfterDelivery: true,
		Forecast: api.ProjectEnvironmentBackupCompletionForecast{
			Status: "estimated", Reason: api.BackupCompletionAfterExpiry, SampleCount: 3,
			EarliestCompletionAt: &completion, LatestCompletionAt: &completion,
			FollowUp: &api.ProjectEnvironmentBackupFollowUp{
				Code: "plan_backup_refresh", CommandArgs: []string{"gregale", "postgres", "backup", "refresh", databaseID, "--plan", "--json"},
				MCPTool: "gregale_plan_postgres_backup_refresh",
				MCPArgs: map[string]string{"project": row.Project, "environment": row.Environment, "app": "alpha", "database": databaseID},
			},
		},
	}}
	newWorkload := api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "other-app", AppID: uuid.NewString()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/v1/projects/environments/backup-alerts" ||
			!slices.Equal(query["environment_id"], []string{row.EnvironmentID}) || query.Get("limit") != "1" {
			t.Errorf("backup alert request escaped consent: %s %s", r.Method, r.URL)
		}
		item := row
		next := "next"
		if query.Get("cursor") == "next" {
			item.Workloads = append(slices.Clone(item.Workloads), newWorkload)
			next = "last"
		}
		_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentBackupAlertPage{
			Items: []api.ProjectEnvironmentBackupAlertItem{item}, CoverageComplete: true, NextCursor: next,
		})
	}))
	t.Cleanup(server.Close)
	opts := environmentTestOptions(server, false)
	opts.AllowedApps["alpha"] = appID
	opts.Environments.Named = map[string]EnvironmentGrant{
		"shop/production": {Project: row.Project, ProjectID: row.ProjectID, Environment: row.Environment,
			EnvironmentID: row.EnvironmentID, Apps: map[string]string{"alpha": appID}},
	}
	opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead}
	session, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
	first := callTool(t, ctx, session, environmentBackupAlertsTool, map[string]any{"limit": 1}, false)
	var items []api.ProjectEnvironmentBackupAlertItem
	if err := json.Unmarshal(first["items"], &items); err != nil || len(items) != 1 ||
		items[0].FollowUp.MCPTool != environmentBackupCheckTool || items[0].FollowUp.MCPArgs == nil || items[0].FollowUp.MCPArgs.IncludeAtRisk ||
		items[0].BackupCheckFollowUp != nil || len(items[0].CompletionForecasts) != 1 ||
		string(first["coverage_complete"]) != "true" || string(first["next_cursor"]) != `"next"` {
		t.Fatalf("missing allowed warning or backup check fallback: %v", first)
	}
	forecast := items[0].CompletionForecasts[0]
	if forecast.DatabaseID != databaseID || forecast.Forecast.Reason != api.BackupCompletionAfterExpiry || forecast.Forecast.FollowUp == nil ||
		forecast.Forecast.FollowUp.MCPTool != "" || forecast.Forecast.FollowUp.MCPArgs != nil {
		t.Fatalf("forecast omitted or exposed an unavailable planning tool: %+v", forecast)
	}
	second := callTool(t, ctx, session, environmentBackupAlertsTool, map[string]any{"limit": 1, "cursor": "next"}, false)
	if string(second["items"]) != "[]" || string(second["coverage_complete"]) != "false" || string(second["next_cursor"]) != `"last"` {
		t.Fatalf("new workload bypassed consent or removed cursor: %v", second)
	}

	opts.Capabilities = append(opts.Capabilities, api.ScopeManagedPostgresManage, api.ScopeStorageManage)
	planner, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
	planned := callTool(t, ctx, planner, environmentBackupAlertsTool, map[string]any{"limit": 1}, false)
	if err := json.Unmarshal(planned["items"], &items); err != nil || len(items) != 1 ||
		items[0].FollowUp.MCPTool != planEnvironmentBackupBatchTool || items[0].BackupCheckFollowUp == nil ||
		items[0].BackupCheckFollowUp.MCPTool != environmentBackupCheckTool || len(items[0].CompletionForecasts) != 1 {
		t.Fatalf("missing batch preview, single outline, or backup check: %v", planned)
	}
	followUp := items[0].CompletionForecasts[0].Forecast.FollowUp
	if followUp == nil || followUp.MCPTool != "gregale_plan_postgres_backup_refresh" || followUp.MCPArgs["database"] != databaseID {
		t.Fatalf("single refresh preview did not match the consented row: %+v", followUp)
	}

	opts.Environments = nil
	appOnly, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
	denied := callTool(t, ctx, appOnly, environmentBackupAlertsTool, map[string]any{"limit": 1}, true)
	if string(denied["code"]) != `"environment_access_denied"` {
		t.Fatalf("app-only grant exposed an environment page: %v", denied)
	}
}
