package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvironmentPostgresBackupBatchFollowUp(t *testing.T) {
	now := time.Now().UTC()
	capture := now.Add(-48 * time.Hour)
	delivery := capture.Add(time.Minute)
	checked := delivery.Add(time.Minute)
	age := now.Sub(capture).Seconds()
	report := api.ProjectEnvironmentBackupCheckResponse{
		ProjectSlug: "shop", ProjectID: "project-one", Environment: "production", EnvironmentID: "env-production",
		EvaluatedAt: now, Code: "environment_backup_check_blocked", Status: "blocked",
		InventoryComplete: true, MaxAgeSource: "policy", MaxAgeSeconds: 86400,
		Policy: &api.ProjectPromotionBackupPolicy{Revision: 2, MaxAgeSeconds: 86400},
		Workloads: []api.ProjectEnvironmentBackupWorkload{
			{WorkloadSlug: "alpha", AppID: "app-one"}, {WorkloadSlug: "beta", AppID: "app-two"}, {WorkloadSlug: "gamma", AppID: "app-three"},
		},
	}
	for i, id := range []string{"db-one", "db-two"} {
		check := api.ManagedPostgresBackupCheck{
			DatabaseID: id, Status: "stale", Code: "backup_archive_stale", Detail: "A fresh backup is required.",
			EvaluatedAt: now, MaxAgeSeconds: 86400, LatestArchiveID: "archive-" + id,
			CapturedAt: &capture, CheckedAt: &checked, LastDeliveredAt: &delivery, ArchiveAgeSeconds: &age,
			LastPassed: &api.ManagedPostgresBackupVerification{
				DatabaseID: id, ArchiveID: "archive-" + id, RunID: uuid.NewString(), State: "passed",
				DeliveredAt: delivery, CapturedAt: &capture, CheckedAt: &checked, FinishedAt: &checked,
			},
		}
		check.Action = check.ReadOnlyAction("")
		bindings := []api.ProjectPromotionRecoveryBinding{}
		for _, workload := range report.Workloads[i*2 : min(i*2+2, len(report.Workloads))] {
			bindings = append(bindings, api.ProjectPromotionRecoveryBinding{
				AppID: workload.AppID, WorkloadSlug: workload.WorkloadSlug, BindingID: "binding-" + workload.AppID, EnvironmentKey: "DATABASE_URL",
			})
		}
		report.Databases = append(report.Databases, api.ProjectEnvironmentBackupDatabase{BackupCheck: check, RefreshPlanAvailable: true, Bindings: bindings})
	}
	report.NextSteps = report.BackupNextSteps()
	report.BatchFollowUp = report.BackupBatchPlanningAction("")
	if report.BatchFollowUp == nil {
		t.Fatal("fixture must contain two eligible databases")
	}
	for _, tc := range []struct {
		name         string
		partial      bool
		readOnly     bool
		noPlanner    bool
		wantFollowUp bool
	}{
		{name: "complete consent", wantFollowUp: true},
		{name: "partial environment consent", partial: true},
		{name: "planner scopes missing", readOnly: true},
		{name: "planner toolset unavailable", noPlanner: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture, _ := newEnvironmentFixture(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/v1/projects/shop/environments/production/backup-check" {
					_ = json.NewEncoder(w).Encode(report)
					return
				}
				fixture.serve(w, r)
			}))
			t.Cleanup(server.Close)
			opts := environmentTestOptions(server, false)
			if !tc.partial {
				opts.AllowedApps["beta"], opts.AllowedApps["gamma"] = "app-two", "app-three"
				target := opts.Environments.Named["shop/production"]
				target.Apps["beta"], target.Apps["gamma"] = "app-two", "app-three"
			}
			opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead}
			if !tc.readOnly {
				opts.Capabilities = append(opts.Capabilities, api.ScopeManagedPostgresManage, api.ScopeStorageManage)
			}
			if tc.noPlanner {
				opts.Toolsets = []string{ToolsetCore, ToolsetDiagnose}
			}
			session, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
			out := callTool(t, ctx, session, environmentBackupCheckTool, map[string]any{"project": "shop", "environment": "production"}, false)
			var action *api.ProjectEnvironmentBackupBatchFollowUp
			if raw, ok := out["batch_follow_up"]; ok {
				if err := json.Unmarshal(raw, &action); err != nil {
					t.Fatal(err)
				}
			}
			if tc.wantFollowUp {
				if !reflect.DeepEqual(action, report.BatchFollowUp) {
					t.Fatalf("exact planner handoff missing: %s", out["batch_follow_up"])
				}
			} else if action != nil {
				t.Fatalf("unavailable planner was suggested: %+v", action)
			}
			if tc.partial {
				if string(out["status"]) != `"incomplete"` || string(out["databases"]) != "[]" || len(out["next_steps"]) != 0 {
					t.Fatalf("partial consent returned environment recovery details: %v", out)
				}
			} else if string(out["status"]) != `"blocked"` || len(out["next_steps"]) == 0 {
				t.Fatalf("backup diagnostics were lost: %v", out)
			}
		})
	}
}
