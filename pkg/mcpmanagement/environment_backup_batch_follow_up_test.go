package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvironmentPostgresBackupBatchFollowUp(t *testing.T) {
	t.Run("stale", func(t *testing.T) { testEnvironmentPostgresBackupBatchFollowUp(t, false) })
	t.Run("at risk", func(t *testing.T) { testEnvironmentPostgresBackupBatchFollowUp(t, true) })
}

func testEnvironmentPostgresBackupBatchFollowUp(t *testing.T, proactive bool) {
	now := time.Now().UTC()
	capture := now.Add(-48 * time.Hour)
	if proactive {
		capture = now.Add(-23 * time.Hour)
	}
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
	if proactive {
		report.Status, report.Code = "ready", "environment_backup_check_passed"
	}
	for i, id := range []string{uuid.NewString(), uuid.NewString()} {
		check := api.ManagedPostgresBackupCheck{
			DatabaseID: id, Status: "stale", Code: "backup_archive_stale", Detail: "A fresh backup is required.",
			EvaluatedAt: now, MaxAgeSeconds: 86400, LatestArchiveID: "archive-" + id,
			CapturedAt: &capture, CheckedAt: &checked, LastDeliveredAt: &delivery, ArchiveAgeSeconds: &age,
			LastPassed: &api.ManagedPostgresBackupVerification{
				DatabaseID: id, ArchiveID: "archive-" + id, RunID: uuid.NewString(), State: "passed",
				DeliveredAt: delivery, CapturedAt: &capture, CheckedAt: &checked, FinishedAt: &checked,
			},
		}
		if proactive {
			check.Status, check.Code, check.Detail = "passed", "backup_archive_fresh", "The latest archive passed verification."
			check.Passed = true
		}
		check.Action = check.ReadOnlyAction("")
		bindings := []api.ProjectPromotionRecoveryBinding{}
		for _, workload := range report.Workloads[i*2 : min(i*2+2, len(report.Workloads))] {
			bindings = append(bindings, api.ProjectPromotionRecoveryBinding{
				AppID: workload.AppID, WorkloadSlug: workload.WorkloadSlug, BindingID: "binding-" + workload.AppID, EnvironmentKey: "DATABASE_URL",
			})
		}
		row := api.ProjectEnvironmentBackupDatabase{BackupCheck: check, RefreshPlanAvailable: !proactive, Bindings: bindings}
		if proactive {
			next := now.Add(2 * time.Hour)
			row.ScheduleTiming = row.BackupScheduleTiming(24*time.Hour, 2*time.Hour, &next, true, "")
			row.ScheduleTiming.CompletionForecast = row.ScheduleTiming.ForecastCompletion([]float64{1500, 1800, 2400})
			row.ScheduleTiming.FollowUp = report.BackupScheduleFollowUp(row, "", true)
		}
		report.Databases = append(report.Databases, row)
	}
	report.NextSteps = report.BackupNextSteps()
	report.ActiveAlert = report.BackupExpiryAlert(7200, "")
	report.BatchFollowUp = report.BackupBatchPlanningAction("")
	report.ProactiveBatchFollowUp = report.ProactiveBackupBatchPlanningAction("")
	field, wantAction := "batch_follow_up", report.BatchFollowUp
	if proactive {
		field, wantAction = "proactive_batch_follow_up", report.ProactiveBatchFollowUp
	}
	if wantAction == nil || wantAction.MCPArgs.IncludeAtRisk != proactive {
		t.Fatal("fixture must contain two eligible databases")
	}
	for _, tc := range []struct {
		name         string
		partial      bool
		readOnly     bool
		noPlanner    bool
		wantFollowUp bool
		forecastOnly bool
	}{
		{name: "complete consent", wantFollowUp: true},
		{name: "partial environment consent", partial: true},
		{name: "planner scopes missing", readOnly: true},
		{name: "planner toolset unavailable", noPlanner: true},
		{name: "single forecast preview", forecastOnly: true},
	} {
		if tc.forecastOnly && !proactive {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			wire := report
			if tc.forecastOnly {
				wire.Databases = slices.Clone(report.Databases)
				wire.ProactiveBatchFollowUp = nil
				row := &wire.Databases[0]
				next := now.Add(45 * time.Minute)
				row.ScheduleTiming = row.BackupScheduleTiming(24*time.Hour, 2*time.Hour, &next, true, "")
				forecast := row.ScheduleTiming.ForecastCompletion([]float64{1500, 1800, 2400})
				row.ScheduleTiming.CompletionForecast = forecast
				forecast.FollowUp = wire.BackupCompletionFollowUp(*row, "", true)
			}
			fixture, _ := newEnvironmentFixture(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/v1/projects/shop/environments/production/backup-check" {
					_ = json.NewEncoder(w).Encode(wire)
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
			if raw, ok := out[field]; ok {
				if err := json.Unmarshal(raw, &action); err != nil {
					t.Fatal(err)
				}
			}
			if tc.wantFollowUp {
				if !reflect.DeepEqual(action, wantAction) {
					t.Fatalf("exact planner handoff missing: %s", out[field])
				}
			} else if action != nil {
				t.Fatalf("unavailable planner was suggested: %+v", action)
			}
			if tc.partial {
				if string(out["status"]) != `"incomplete"` || string(out["databases"]) != "[]" || len(out["next_steps"]) != 0 {
					t.Fatalf("partial consent returned environment recovery details: %v", out)
				}
			} else if string(out["status"]) != `"`+report.Status+`"` ||
				proactive && len(out["active_alert"]) == 0 || !proactive && len(out["next_steps"]) == 0 {
				t.Fatalf("backup diagnostics were lost: %v", out)
			}
			if proactive && !tc.partial {
				var rows []api.ProjectEnvironmentBackupDatabase
				if err := json.Unmarshal(out["databases"], &rows); err != nil || len(rows) != 2 || rows[0].ScheduleTiming == nil ||
					!reflect.DeepEqual(rows[0].ScheduleTiming.CompletionForecast, wire.Databases[0].ScheduleTiming.CompletionForecast) {
					t.Fatalf("completion forecast changed or disappeared: %s (%v)", out["databases"], err)
				}
			}
		})
	}
}
