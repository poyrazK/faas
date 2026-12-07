package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectEnvironmentBackupCheckCLI(t *testing.T) {
	const path = "/v1/projects/shop/environments/production/backup-check"
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const operationID = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const archiveID = "d38e23e3-63d7-4827-9f8d-58db07b794e2"
	for _, tc := range []struct {
		name  string
		args  []string
		want  string
		code  int
		human bool
	}{
		{"policy with no bindings", nil, "not_applicable", 0, false},
		{"blocked explicit", []string{"--max-age", "1d"}, "blocked", 1, false},
		{"blocked text", []string{"--max-age", "1d"}, "blocked", 1, true},
		{"batch with cleanup", nil, "blocked", 1, true},
		{"explicit check without policy", []string{"--max-age", "1d"}, "blocked", 1, true},
		{"incomplete", nil, "incomplete", 1, false},
		{"ready JSON", nil, "ready", 0, false},
		{"ready text", nil, "ready", 0, true},
		{"completion forecast text", nil, "ready", 0, true},
		{"at-risk batch JSON", nil, "ready", 0, false},
		{"at-risk batch text", nil, "ready", 0, true},
		{"follow completed refresh", []string{"--database-id", databaseID, "--refresh-id", operationID}, "ready", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetJSONOut(t)
			batch := tc.name == "batch with cleanup"
			proactive := strings.HasPrefix(tc.name, "at-risk batch")
			forecast := tc.name == "completion forecast text"
			oldOut, oldErr, oldJSON := osStdout, osStderr, jsonOutput
			var out, errOut bytes.Buffer
			osStdout, osStderr, jsonOutput = &out, &errOut, !tc.human
			t.Cleanup(func() { osStdout, osStderr, jsonOutput = oldOut, oldErr, oldJSON })
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != path {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
				}
				now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
				report := api.ProjectEnvironmentBackupCheckResponse{
					ProjectSlug: "shop", ProjectID: "project-id", Environment: "production", EnvironmentID: "environment-id",
					EvaluatedAt: now, Code: "environment_backup_check_" + tc.want, InventoryComplete: tc.want != "incomplete",
					Status: tc.want, MaxAgeSeconds: 86400, MaxAgeSource: "policy", Policy: &api.ProjectPromotionBackupPolicy{Revision: 1, MaxAgeSeconds: 86400},
					Workloads: []api.ProjectEnvironmentBackupWorkload{}, Databases: []api.ProjectEnvironmentBackupDatabase{},
				}
				if tc.want == "blocked" {
					if !batch {
						if r.URL.Query().Get("max_age") != "24h0m0s" {
							t.Errorf("explicit age missing: %s", r.URL)
						}
						report.MaxAgeSource = "explicit"
					}
					report.Workloads = append(report.Workloads, api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "api", AppID: "app-one"})
					check := api.ManagedPostgresBackupCheck{
						DatabaseID: "db-one", Status: "unverified", Code: "backup_verification_missing", Detail: "The latest archive needs verification.",
						EvaluatedAt: now, MaxAgeSeconds: 86400, LatestArchiveID: "archive-b",
					}
					check.Action = check.ReadOnlyAction("")
					report.Databases = append(report.Databases, api.ProjectEnvironmentBackupDatabase{
						BackupCheck: check,
						Bindings:    []api.ProjectPromotionRecoveryBinding{{AppID: "app-one", WorkloadSlug: "api", BindingID: "binding-id", EnvironmentKey: "DATABASE_URL"}},
					})
				} else if r.URL.Query().Has("max_age") {
					t.Errorf("unexpected explicit age: %s", r.URL)
				}
				if tc.want == "ready" {
					captured := now.Add(-23*time.Hour - 15*time.Minute)
					delivered, checked := captured.Add(time.Minute), captured.Add(2*time.Minute)
					age, remaining, freshness := now.Sub(captured).Seconds(), 2700.0, now.Add(45*time.Minute)
					check := api.ManagedPostgresBackupCheck{
						DatabaseID: databaseID, Status: "passed", Code: "backup_archive_fresh", Detail: "The latest archive passed verification.",
						Passed: true, EvaluatedAt: now, MaxAgeSeconds: 86400, LatestArchiveID: "archive-a", LastDeliveredAt: &delivered,
						CapturedAt: &captured, CheckedAt: &checked, ArchiveAgeSeconds: &age, LastPassed: &api.ManagedPostgresBackupVerification{
							DatabaseID: databaseID, ArchiveID: "archive-a", RunID: "6fc50af6-56e0-496d-9ac8-48bc8747b380", State: "passed",
							DeliveredAt: delivered, CapturedAt: &captured, CheckedAt: &checked, FinishedAt: &checked,
						},
					}
					report.FreshUntil, report.SecondsRemaining, report.FirstExpiringDatabaseID = &freshness, &remaining, check.DatabaseID
					report.Workloads = []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "api", AppID: "app-one"}}
					report.Databases = []api.ProjectEnvironmentBackupDatabase{{
						BackupCheck: check, Bindings: []api.ProjectPromotionRecoveryBinding{{AppID: "app-one", WorkloadSlug: "api", BindingID: "binding-id"}},
					}}
					start := freshness.Add(time.Hour)
					row := &report.Databases[0]
					if forecast {
						start = freshness.Add(-15 * time.Minute)
					}
					row.ScheduleTiming = row.BackupScheduleTiming(24*time.Hour, 2*time.Hour, &start, forecast, "")
					if forecast {
						row.ScheduleTiming.CompletionForecast = row.ScheduleTiming.ForecastCompletion([]float64{1500, 1800, 2400})
						row.ScheduleTiming.CompletionForecast.FollowUp = report.BackupCompletionFollowUp(*row, "", true)
					}
					row.ScheduleTiming.FollowUp = report.BackupScheduleFollowUp(*row, "", true)
					if proactive {
						second := *row
						second.BackupCheck.DatabaseID = "61942b2f-7d08-4d07-ac6e-b973fe20dfae"
						passed := *check.LastPassed
						passed.DatabaseID = second.BackupCheck.DatabaseID
						second.BackupCheck.LastPassed = &passed
						second.Bindings = []api.ProjectPromotionRecoveryBinding{{AppID: "app-one", WorkloadSlug: "api", BindingID: "analytics", EnvironmentKey: "ANALYTICS_DATABASE_URL"}}
						second.ScheduleTiming = second.BackupScheduleTiming(24*time.Hour, 2*time.Hour, &freshness, false, "")
						second.ScheduleTiming.FollowUp = report.BackupScheduleFollowUp(second, "", true)
						report.Databases = append(report.Databases, second)
					}
				}
				if tc.name == "explicit check without policy" {
					report.Policy = nil
				}
				if tc.name == "blocked text" || batch {
					delivery := now.Add(-time.Minute)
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
						DatabaseID: "db-two", Status: "stale", Code: "backup_archive_stale", Detail: "The latest verified archive is stale.",
						EvaluatedAt: now, MaxAgeSeconds: 86400, LatestArchiveID: "archive-old", LastDeliveredAt: &delivered,
						CapturedAt: &captured, CheckedAt: &checked, ArchiveAgeSeconds: &age, LastPassed: &api.ManagedPostgresBackupVerification{
							DatabaseID: "db-two", ArchiveID: "archive-old", RunID: "e0e6e05a-761b-4403-bcf9-be3dde9ac415", State: "passed",
							DeliveredAt: delivered, CapturedAt: &captured, CheckedAt: &checked, FinishedAt: &checked,
						},
					}
					stale.Action = stale.ReadOnlyAction("")
					report.Databases = append(report.Databases, api.ProjectEnvironmentBackupDatabase{
						BackupCheck: stale, DeliveryErrorCode: "destination_unavailable",
						Bindings: []api.ProjectPromotionRecoveryBinding{
							{AppID: "app-one", WorkloadSlug: "api", BindingID: "secondary", EnvironmentKey: "REPORTING_DATABASE_URL"},
							{AppID: "app-one", WorkloadSlug: "api", BindingID: "tertiary", EnvironmentKey: "ANALYTICS_DATABASE_URL"},
						},
					})
					if batch {
						report.Databases[1].DeliveryErrorCode = ""
						report.Databases[1].RefreshPlanAvailable = true
						stale.DatabaseID = "db-three"
						receipt := *stale.LastPassed
						receipt.DatabaseID = stale.DatabaseID
						stale.LastPassed = &receipt
						stale.Action = stale.ReadOnlyAction("")
						report.Databases = append(report.Databases, api.ProjectEnvironmentBackupDatabase{
							BackupCheck: stale, RefreshPlanAvailable: true,
							Bindings: []api.ProjectPromotionRecoveryBinding{{AppID: "app-one", WorkloadSlug: "api", BindingID: "batch-third", EnvironmentKey: "SECOND_DATABASE_URL"}},
						})
						report.BatchFollowUp = report.BackupBatchPlanningAction("")
					}
				}
				if tc.name == "follow completed refresh" {
					if r.URL.Query().Get("database_id") != databaseID || r.URL.Query().Get("refresh_id") != operationID {
						t.Errorf("incorrect refresh selector: %s", r.URL)
					}
					row := &report.Databases[0]
					row.Refresh = &api.ProjectEnvironmentBackupRefreshStatus{OperationID: operationID, ArchiveID: archiveID, State: "passed"}
				}
				report.ActiveAlert = report.BackupExpiryAlert(7200, "")
				report.NextSteps = report.BackupNextSteps()
				report.ProactiveBatchFollowUp = report.ProactiveBackupBatchPlanningAction("")
				writeJSONTest(w, report)
			}))
			t.Cleanup(srv.Close)
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "test-token")
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			if code := cmdProjectsEnvironments(append([]string{"backup-check", "shop", "production"}, tc.args...)); code != tc.code {
				t.Fatalf("exit=%d stdout=%s stderr=%s", code, &out, &errOut)
			}
			if tc.human {
				if forecast {
					if !strings.Contains(out.String(), "Estimated completion 2026-12-01T12:55:00Z to 2026-12-01T13:10:00Z (3 comparable runs) [completion_at_or_after_expiry]") ||
						!strings.Contains(out.String(), "gregale postgres backup refresh "+databaseID+" --plan --json") {
						t.Fatalf("estimated completion or single database preview missing: %s", &out)
					}
					return
				}
				if proactive {
					if strings.Count(out.String(), "gregale environment backup-refresh plan shop production --include-at-risk --json") != 1 ||
						strings.Contains(out.String(), "gregale postgres backup refresh ") ||
						!strings.Contains(out.String(), "Schedule timing [schedule_at_expiry]") ||
						!strings.Contains(out.String(), "Schedule timing [schedule_after_expiry]") {
						t.Fatalf("proactive batch or schedule evidence missing: %s", &out)
					}
					return
				}
				if batch {
					if strings.Count(out.String(), "gregale environment backup-refresh plan shop production --json") != 1 ||
						strings.Contains(out.String(), "gregale postgres backup refresh ") ||
						!strings.Contains(out.String(), "Next step [wait_for_cleanup]") ||
						strings.Count(out.String(), "Next step [refresh_delivery]") != 2 {
						t.Fatalf("batch guidance or per-database reasons missing: %s", &out)
					}
					return
				}
				if tc.name == "explicit check without policy" {
					if !strings.Contains(out.String(), "Repeat the backup check with the same --max-age to confirm readiness.") {
						t.Fatalf("readiness guidance for explicit check without a policy is missing: %s", &out)
					}
					return
				}
				if tc.want == "blocked" {
					if !strings.Contains(out.String(), "Next step [wait_for_cleanup]") || strings.Count(out.String(), "Next step [refresh_delivery]") != 1 ||
						!strings.Contains(out.String(), "REPORTING_DATABASE_URL") || !strings.Contains(out.String(), "ANALYTICS_DATABASE_URL") ||
						!strings.Contains(out.String(), "Recorded failure [destination_unavailable]") ||
						!strings.Contains(out.String(), "postgres backup-schedule db-two --json") ||
						!strings.Contains(out.String(), "Retry promotion after the environment backup check is ready under the saved policy.") {
						t.Fatalf("recovery guidance missing from human output: %s", &out)
					}
					return
				}
				if !strings.Contains(out.String(), "Fresh until 2026-12-01T12:45:00Z (45m0s remaining at check time, first expiring database "+databaseID+")") ||
					!strings.Contains(out.String(), "Backup expiry alert warning [environment_backup_expiring]") ||
					!strings.Contains(out.String(), "Schedule timing [schedule_after_expiry]") ||
					!strings.Contains(out.String(), "Scheduled start 2026-12-01T13:45:00Z (1h0m0s after expiry)") ||
					!strings.Contains(out.String(), "The scheduled archive requires manual verification after delivery.") ||
					!strings.Contains(out.String(), "gregale postgres backup refresh "+databaseID+" --plan --json") ||
					!strings.Contains(out.String(), "postgres backup status "+databaseID+" --run-id 6fc50af6-56e0-496d-9ac8-48bc8747b380 --json") {
					t.Fatalf("deadline missing from human output: %s", &out)
				}
				return
			}
			var report api.ProjectEnvironmentBackupCheckResponse
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Status != tc.want || report.Ready() != (tc.code == 0) {
				t.Fatalf("unexpected JSON verdict: %s (%v)", &out, err)
			}
			if tc.want == "blocked" && (len(report.NextSteps) != 1 || report.NextSteps[0].Kind != "verify_current_archive" ||
				report.NextSteps[0].DatabaseID != "db-one" || report.NextSteps[0].ArchiveID != "archive-b") {
				t.Fatalf("recovery step missing from JSON output: %s", &out)
			}
			if tc.want == "ready" && (report.FreshUntil == nil || report.FreshUntil.Format(time.RFC3339) != "2026-12-01T12:45:00Z" ||
				report.SecondsRemaining == nil || *report.SecondsRemaining != 2700 || report.FirstExpiringDatabaseID != report.Databases[0].BackupCheck.DatabaseID ||
				report.ActiveAlert == nil || report.ActiveAlert.Status != "warning") {
				t.Fatalf("deadline missing from JSON output: %s", &out)
			}
			if tc.want == "ready" {
				if timing := report.Databases[0].ScheduleTiming; timing == nil || timing.Code != api.BackupScheduleStartsAfterExpiry ||
					timing.SecondsBeforeExpiry == nil || *timing.SecondsBeforeExpiry != -3600 ||
					timing.FollowUp == nil || timing.FollowUp.MCPArgs["database"] != databaseID {
					t.Fatalf("schedule timing missing from JSON output: %s", &out)
				}
			}
			if proactive {
				action := report.ProactiveBatchFollowUp
				if action == nil || action.EligibleDatabaseCount != 2 || !action.MCPArgs.IncludeAtRisk || report.BatchFollowUp != nil {
					t.Fatalf("proactive batch missing from JSON output: %s", &out)
				}
			} else if report.ProactiveBatchFollowUp != nil {
				t.Fatalf("ineligible check offered a proactive batch: %s", &out)
			}
			if tc.name == "follow completed refresh" {
				if refresh := report.RefreshStatus(databaseID); refresh == nil || refresh.OperationID != operationID ||
					refresh.ArchiveID != archiveID || refresh.State != "passed" || report.MaxAgeSource != "policy" {
					t.Fatalf("refresh and saved-policy verdict lost: %s", &out)
				}
			}
		})
	}
}
