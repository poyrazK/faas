package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvironmentPostgresBackupCheckConsent(t *testing.T) {
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const operationID = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const archiveID = "d38e23e3-63d7-4827-9f8d-58db07b794e2"
	for _, tc := range []struct {
		name   string
		app    api.ProjectEnvironmentBackupWorkload
		status string
		ready  bool
	}{
		{"consented", api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "alpha", AppID: "app-one"}, "blocked", false},
		{"ready", api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "alpha", AppID: "app-one"}, "ready", true},
		{"ready with planner", api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "alpha", AppID: "app-one"}, "ready", true},
		{"follow completed refresh", api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "alpha", AppID: "app-one"}, "ready", true},
		{"follow with incomplete inventory", api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "beta", AppID: "app-other"}, "incomplete", true},
		{"unconsented workload without binding", api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "beta", AppID: "app-other"}, "incomplete", true},
		{"unconsented blocker", api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "beta", AppID: "app-other"}, "incomplete", false},
		{"changed consented identity", api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "alpha", AppID: "app-other"}, "incomplete", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			canPlan := tc.name == "ready with planner"
			fixture, _ := newEnvironmentFixture(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/apps/alpha/resource-inventory":
					_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{
						SchemaVersion: 1, AppID: "app-one", ProjectID: "project-one", EnvironmentID: "env-production",
						Scope: "production", Kind: "databases", Limit: 100, Total: 1, GeneratedAt: time.Now(),
						Items: []api.AppResourceInventoryItem{{
							ID: databaseID, AppID: "app-one", Scope: "production", Name: "orders", Region: "test", State: "ready", PostgresMajor: 16,
							Binding: &api.AppResourceInventoryBinding{ID: "binding-id", DatabaseID: databaseID, AppID: "app-one", Scope: "production", Access: "read_write", State: "ready", EnvironmentKey: "DATABASE_URL"},
						}},
					})
					return
				case "/v1/postgres/databases/" + databaseID + "/backup-refreshes/plan":
					if r.Method != http.MethodGet || !canPlan {
						t.Errorf("unexpected refresh preview request: %s %s", r.Method, r.URL)
					}
					_ = json.NewEncoder(w).Encode(api.ManagedPostgresBackupRefreshPlan{
						DatabaseID: databaseID, BucketAppID: "app-one", BucketID: "my-backups", DailyAtUTC: "15:00",
						NextRunAt: time.Now().Add(time.Hour), PlanDigest: strings.Repeat("a", 64),
						PromotionReadinessNotice: "Delivery can temporarily block promotion until verification and cleanup finish.",
					})
					return
				}
				if r.URL.Path != "/v1/projects/shop/environments/production/backup-check" {
					fixture.serve(w, r)
					return
				}
				if r.Method != http.MethodGet || tc.ready && r.URL.Query().Has("max_age") ||
					!tc.ready && r.URL.Query().Get("max_age") != "24h0m0s" {
					t.Errorf("unexpected backup check: %s %s", r.Method, r.URL)
				}
				now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
				check := api.ManagedPostgresBackupCheck{
					DatabaseID: "db-production", Status: "unverified", Code: "backup_verification_missing",
					Detail: "The latest delivery needs verification.", EvaluatedAt: now, MaxAgeSeconds: 86400,
					LatestArchiveID: "archive-b",
				}
				check.Action = check.ReadOnlyAction("")
				workloads := []api.ProjectEnvironmentBackupWorkload{tc.app}
				bindingWorkload := tc.app
				if tc.app.WorkloadSlug == "beta" {
					bindingWorkload = api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "alpha", AppID: "app-one"}
					workloads = append(workloads, bindingWorkload)
				}
				report := api.ProjectEnvironmentBackupCheckResponse{
					ProjectSlug: "shop", ProjectID: "project-one", Environment: "production", EnvironmentID: "env-production",
					EvaluatedAt: now, InventoryComplete: true, MaxAgeSource: "explicit", MaxAgeSeconds: 86400,
					Code: "environment_backup_check_blocked", Status: "blocked", Workloads: workloads,
					Databases: []api.ProjectEnvironmentBackupDatabase{{
						BackupCheck: check, Bindings: []api.ProjectPromotionRecoveryBinding{{
							WorkloadSlug: bindingWorkload.WorkloadSlug, AppID: bindingWorkload.AppID, BindingID: "binding-id", EnvironmentKey: "DATABASE_URL",
						}},
					}},
				}
				if tc.ready {
					report.Status, report.Code = "ready", "environment_backup_check_passed"
					report.MaxAgeSource = "policy"
					report.Policy = &api.ProjectPromotionBackupPolicy{Revision: 2, MaxAgeSeconds: 86400}
					captured := now.Add(-23*time.Hour - 15*time.Minute)
					delivered, checked := captured.Add(time.Minute), captured.Add(2*time.Minute)
					age, remaining, deadline := now.Sub(captured).Seconds(), 2700.0, now.Add(45*time.Minute)
					check.Passed, check.Status, check.Code = true, "passed", "backup_archive_fresh"
					check.DatabaseID = databaseID
					check.Detail, check.Action = "The latest archive passed verification.", nil
					check.CapturedAt, check.LastDeliveredAt, check.CheckedAt, check.ArchiveAgeSeconds = &captured, &delivered, &checked, &age
					check.LastPassed = &api.ManagedPostgresBackupVerification{
						DatabaseID: check.DatabaseID, ArchiveID: check.LatestArchiveID, RunID: "6fc50af6-56e0-496d-9ac8-48bc8747b380",
						State: "passed", DeliveredAt: delivered, CapturedAt: &captured, CheckedAt: &checked, FinishedAt: &checked,
					}
					report.Databases[0].BackupCheck = check
					report.FreshUntil, report.SecondsRemaining, report.FirstExpiringDatabaseID = &deadline, &remaining, check.DatabaseID
					start := deadline.Add(time.Hour)
					row := &report.Databases[0]
					row.ScheduleTiming = row.BackupScheduleTiming(24*time.Hour, 2*time.Hour, &start, true, "")
					row.ScheduleTiming.FollowUp = report.BackupScheduleFollowUp(*row, "", true)
				}
				if strings.HasPrefix(tc.name, "follow ") {
					row := &report.Databases[0]
					if r.URL.Query().Has("refresh_id") {
						if tc.status == "incomplete" || r.URL.Query().Get("database_id") != databaseID || r.URL.Query().Get("refresh_id") != operationID {
							t.Errorf("unexpected scoped refresh read: %s", r.URL)
						}
						row.Refresh = &api.ProjectEnvironmentBackupRefreshStatus{OperationID: operationID, ArchiveID: archiveID, State: "passed"}
					}
				}
				report.ActiveAlert = report.BackupExpiryAlert(7200, "")
				if tc.name == "consented" {
					delivery := now.Add(-time.Second)
					waiting := &report.Databases[0].BackupCheck
					waiting.Status, waiting.Code = "cleanup_pending", "backup_verification_cleanup_pending"
					waiting.LastDeliveredAt = &delivery
					waiting.LatestRun = &api.ManagedPostgresBackupVerification{
						DatabaseID: waiting.DatabaseID, ArchiveID: waiting.LatestArchiveID, State: "cleaning_up", DeliveredAt: delivery,
						RunID: "6fc50af6-56e0-496d-9ac8-48bc8747b380",
					}
					waiting.Action = waiting.ReadOnlyAction("")

					captured := now.Add(-25 * time.Hour)
					delivered, checked := captured.Add(time.Minute), captured.Add(2*time.Minute)
					age := now.Sub(captured).Seconds()
					stale := api.ManagedPostgresBackupCheck{
						DatabaseID: "db-reporting", Status: "stale", Code: "backup_archive_stale", Detail: "The latest verified archive is stale.",
						EvaluatedAt: now, MaxAgeSeconds: 86400, LatestArchiveID: "archive-old", LastDeliveredAt: &delivered,
						CapturedAt: &captured, CheckedAt: &checked, ArchiveAgeSeconds: &age, LastPassed: &api.ManagedPostgresBackupVerification{
							DatabaseID: "db-reporting", ArchiveID: "archive-old", RunID: "e0e6e05a-761b-4403-bcf9-be3dde9ac415", State: "passed",
							DeliveredAt: delivered, CapturedAt: &captured, CheckedAt: &checked, FinishedAt: &checked,
						},
					}
					stale.Action = stale.ReadOnlyAction("")
					report.Databases = append(report.Databases, api.ProjectEnvironmentBackupDatabase{
						BackupCheck: stale, DeliveryErrorCode: "destination_unavailable",
						Bindings: []api.ProjectPromotionRecoveryBinding{
							{WorkloadSlug: tc.app.WorkloadSlug, AppID: tc.app.AppID, BindingID: "secondary", EnvironmentKey: "REPORTING_DATABASE_URL"},
							{WorkloadSlug: tc.app.WorkloadSlug, AppID: tc.app.AppID, BindingID: "tertiary", EnvironmentKey: "ANALYTICS_DATABASE_URL"},
						},
					})
				}
				report.NextSteps = report.BackupNextSteps()
				_ = json.NewEncoder(w).Encode(report)
			}))
			t.Cleanup(srv.Close)
			opts := environmentTestOptions(srv, false)
			opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead}
			if canPlan {
				opts.Capabilities = append(opts.Capabilities, api.ScopeManagedPostgresManage, api.ScopeStorageManage)
			}
			cs, ctx := connectConfiguredTestServer(t, srv, opts, "2026-07-28")
			args := map[string]any{"project": "shop", "environment": "production"}
			if !tc.ready {
				args["max_age"] = "1d"
			}
			if strings.HasPrefix(tc.name, "follow ") {
				args["database_id"], args["refresh_id"] = databaseID, operationID
			}
			out := callTool(t, ctx, cs, environmentBackupCheckTool, args, false)
			raw, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			var report api.ProjectEnvironmentBackupCheckResponse
			if err := json.Unmarshal(raw, &report); err != nil || report.Status != tc.status || report.Ready() != (tc.status == "ready") {
				t.Fatalf("unexpected verdict: %s (%v)", raw, err)
			}
			if tc.status == "incomplete" {
				if report.InventoryComplete || len(report.Databases) != 0 || len(report.Workloads) != 0 ||
					report.Code != "environment_backup_check_consent_incomplete" || report.FreshUntil != nil || report.SecondsRemaining != nil ||
					report.FirstExpiringDatabaseID != "" || report.ActiveAlert != nil || len(report.NextSteps) != 0 || strings.Contains(string(raw), "db-production") ||
					strings.Contains(string(raw), "app-other") || strings.Contains(string(raw), operationID) || strings.Contains(string(raw), archiveID) ||
					strings.Contains(string(raw), "schedule_timing") {
					t.Fatalf("partial consent leaked details: %s", raw)
				}
			} else if tc.status == "ready" {
				if timing := report.Databases[0].ScheduleTiming; timing == nil || timing.Code != api.BackupScheduleStartsAfterExpiry ||
					timing.SecondsBeforeExpiry == nil || *timing.SecondsBeforeExpiry != -3600 || timing.FollowUp == nil {
					t.Fatalf("schedule timing missing from consented output: %s", raw)
				}
				early := report.Databases[0].ScheduleTiming.FollowUp
				if canPlan {
					if early.MCPTool != planPostgresBackupRefreshTool || early.MCPArgs["database"] != databaseID ||
						early.MCPArgs["app"] != "alpha" || early.MCPArgs["project"] != "shop" || early.MCPArgs["environment"] != "production" {
						t.Fatalf("refresh follow-up did not address the consented binding: %+v", early)
					}
					preview := callTool(t, ctx, cs, early.MCPTool, early.MCPArgs, false)
					if string(preview["bucket_id"]) != `"my-backups"` || !strings.Contains(string(preview["promotion_readiness_notice"]), "verification and cleanup") {
						t.Fatalf("refresh preview lost destination or readiness notice: %v", preview)
					}
				} else if early.MCPTool != "" || len(early.MCPArgs) != 0 {
					t.Fatalf("read-only MCP advertised a planner outside its tool catalog: %+v", early)
				}
				if report.FreshUntil == nil || report.FreshUntil.Format(time.RFC3339) != "2026-12-01T12:45:00Z" ||
					report.SecondsRemaining == nil || *report.SecondsRemaining != 2700 || report.FirstExpiringDatabaseID != report.Databases[0].BackupCheck.DatabaseID ||
					report.ActiveAlert == nil || report.ActiveAlert.Status != "warning" || report.ActiveAlert.Databases[0].Action.RunID != "6fc50af6-56e0-496d-9ac8-48bc8747b380" {
					t.Fatalf("deadline missing from consented output: %s", raw)
				}
				if tc.name == "follow completed refresh" {
					if refresh := report.RefreshStatus(databaseID); refresh == nil || refresh.OperationID != operationID ||
						refresh.ArchiveID != archiveID || refresh.State != "passed" {
						t.Fatalf("consented operation missing: %s", raw)
					}
				}
			} else {
				if !report.InventoryComplete || len(report.NextSteps) != 2 {
					t.Fatalf("consented verdict lost evidence: %s", raw)
				}
				cleanup, stale := report.NextSteps[0], report.NextSteps[1]
				if cleanup.Kind != "wait_for_cleanup" || cleanup.ArchiveID != "archive-b" || cleanup.RunID != "6fc50af6-56e0-496d-9ac8-48bc8747b380" ||
					cleanup.Action == nil || cleanup.Action.RunID != cleanup.RunID || cleanup.RetryWhen != "explicit_check_ready" ||
					stale.Kind != "refresh_delivery" || stale.FailureCode != "destination_unavailable" || stale.ArchiveID != "archive-old" ||
					stale.Action.RunID != stale.RunID || len(stale.Bindings) != 2 || stale.FollowUp == nil || stale.FollowUp.Code != "inspect_backup_destination" {
					t.Fatalf("consented verdict lost recovery steps: %s", raw)
				}
			}
		})
	}
}
