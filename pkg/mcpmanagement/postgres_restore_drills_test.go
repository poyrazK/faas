package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreDrillsRequireCurrentBindingConsent(t *testing.T) {
	fixture := &queryFixture{operationFixture: &operationFixture{base: newLocalFixture(t, true, "release-base"), revision: 1, values: map[string]string{}}}
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const runID = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const successID = "d38e23e3-63d7-4827-9f8d-58db07b794e2"
	var reads atomic.Int32
	var checks atomic.Int32
	var plans, schedules, backupReads, backupChecks atomic.Int32
	var briefs atomic.Int32
	var bindingRemoved, removeAfterRead atomic.Bool
	var briefResolved atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/v1/apps/alpha/resource-inventory":
			appID := fixture.base.app.ID
			items := []api.AppResourceInventoryItem{}
			if !bindingRemoved.Load() {
				items = append(items, api.AppResourceInventoryItem{ID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Name: "orders", Region: "test", State: "ready", PostgresMajor: 17,
					Binding: &api.AppResourceInventoryBinding{ID: "binding-1", DatabaseID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Access: "read_write", State: "ready", EnvironmentKey: "DATABASE_URL"}})
			}
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID, Scope: api.DefaultEnvScope, Kind: "databases", Limit: 100,
				Total: int64(len(items)), GeneratedAt: time.Now(), Items: items})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs":
			reads.Add(1)
			if r.URL.Query().Get("limit") != "1" {
				t.Errorf("history page size missing: %s", r.URL.RawQuery)
			}
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillList{SourceDatabaseID: databaseID, Items: []api.ManagedPostgresRestoreDrillRun{{
				RunID: runID, SourceDatabaseID: databaseID, Status: "failed", Step: "cleanup", Code: "restore_drill_sql_check_failed",
			}}})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/check":
			checks.Add(1)
			if r.URL.Query().Get("max_age") != "168h0m0s" {
				t.Errorf("check age limit missing: %s", r.URL.RawQuery)
			}
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			at := time.Now().UTC()
			checkedAt, age := at.Add(-1250*time.Millisecond), 1.25
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: databaseID, EvaluatedAt: at,
				MaxAgeSeconds: 7 * 24 * 3600, Status: "failed", Code: "restore_drill_failed",
				LatestAttempt:         &api.ManagedPostgresRestoreDrillRun{RunID: runID, SourceDatabaseID: databaseID, Status: "failed", Step: "cleanup"},
				LastSuccess:           &api.ManagedPostgresRestoreDrillRun{RunID: successID, SourceDatabaseID: databaseID, Status: "passed", Step: "complete", CheckedAt: &checkedAt},
				LastSuccessAgeSeconds: &age,
			})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/plan":
			plans.Add(1)
			if r.URL.Query().Get("expect_table") != "public.orders" {
				t.Errorf("plan table missing: %s", r.URL.RawQuery)
			}
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillPlan{
				SourceDatabaseID: databaseID, Status: "blocked", Code: "restore_drill_branch_limit", EvaluatedAt: time.Now().UTC(),
				ExpectTable: "public.orders", CopyTTLSeconds: 7200, Billing: "standard_branch_usage", NextAction: "free_branch_slot",
				BranchCapacity: &api.ManagedPostgresRestoreDrillBranchCapacity{Limit: 1, Used: 1, Available: 0},
			})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/schedule":
			schedules.Add(1)
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			due := time.Now().UTC()
			retry := due.Add(5 * time.Minute)
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillSchedule{
				SourceDatabaseID: databaseID, Enabled: true, Status: "blocked", Code: "restore_drill_branch_limit",
				NextAction: "free_branch_slot", Billing: "standard_branch_usage", EverySeconds: 86400, NextDueAt: &due, RetryAt: &retry,
			})
		case "/v1/postgres/databases/" + databaseID + "/backup-verifications/check":
			backupChecks.Add(1)
			if r.URL.Query().Get("max_age") != "24h0m0s" {
				t.Errorf("backup check age limit missing: %s", r.URL.RawQuery)
			}
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			check := api.ManagedPostgresBackupCheck{
				DatabaseID: databaseID, EvaluatedAt: time.Now().UTC(), MaxAgeSeconds: 86400,
				Status: "unverified", Code: "backup_verification_missing", Detail: "The latest delivery has no passing verification.",
				LatestArchiveID: "1cd99b11-a48e-4ee0-b6e0-bf84b2fb3301",
			}
			check.Action = check.ReadOnlyAction("")
			_ = json.NewEncoder(w).Encode(check)
		case "/v1/postgres/databases/" + databaseID + "/backup-verifications":
			backupReads.Add(1)
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			at := time.Now().UTC()
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresBackupVerificationStatus{
				DatabaseID: databaseID, LastDeliveredAt: &at, DeliveryVerifiable: true, VerifiedLatest: true,
				LastPassed: &api.ManagedPostgresBackupVerification{DatabaseID: databaseID, RunID: successID, State: "passed", CheckedAt: &at},
			})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/recovery-status":
			briefs.Add(1)
			if r.URL.Query().Get("max_age") != "168h0m0s" {
				t.Errorf("recovery brief age limit missing: %s", r.URL.RawQuery)
			}
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			at := time.Now().UTC()
			item := api.ManagedPostgresRecoveryItem{
				DatabaseID: databaseID, Name: "orders", Status: "failed", Code: "restore_drill_failed",
				NextAction: "inspect_restore_drill_run", NeedsAttention: true,
				Evidence: &api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: databaseID, EvaluatedAt: at,
					MaxAgeSeconds: 604800, Status: "failed",
					LatestAttempt: &api.ManagedPostgresRestoreDrillRun{SourceDatabaseID: databaseID, RunID: runID, Status: "failed"}},
				Alerts: []api.ManagedPostgresRecoveryAlert{{RunID: runID, Condition: "failed", EmailStatus: "sent"}},
			}
			action := &api.ManagedPostgresRecoveryAction{Code: item.NextAction, DatabaseID: databaseID, RunID: runID,
				CommandArgs: []string{"gregale", "postgres", "restore-drill-status", databaseID, runID, "--json"}}
			if briefResolved.Load() {
				passed := &api.ManagedPostgresRestoreDrillRun{SourceDatabaseID: databaseID, RunID: successID, Status: "passed", CheckedAt: &at}
				item.Status, item.Code, item.NextAction, item.NeedsAttention = "passed", "restore_drill_check_passed", "none", false
				item.Evidence.Status, item.Evidence.Passed = "passed", true
				item.Evidence.LatestAttempt, item.Evidence.LastSuccess = passed, passed
				item.Alerts[0].ResolvedAt, item.Alerts[0].Resolution = &at, "verified"
				action = nil
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRecoveryBrief{EvaluatedAt: at, MaxAgeSeconds: 604800, Database: item, Action: action})
		default:
			fixture.serve(w, r)
		}
	}))
	defer backend.Close()
	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}, agentKey: true,
		Capabilities: []string{api.ScopeManagedPostgresRead}, Environments: &EnvironmentConsent{}}
	client, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	args := postgresRestoreDrillsArgs{App: "alpha", Database: "orders", Limit: 1}
	out := callTool(t, ctx, client, postgresRestoreDrillsTool, args, false)
	var rows []api.ManagedPostgresRestoreDrillRun
	if err := json.Unmarshal(out["items"], &rows); err != nil || len(rows) != 1 || rows[0].RunID != runID || rows[0].Step != "cleanup" {
		t.Fatalf("unexpected drill history: %v (%v)", out, err)
	}
	unbound := args
	unbound.Database = "other"
	callTool(t, ctx, client, postgresRestoreDrillsTool, unbound, true)
	if reads.Load() != 1 {
		t.Fatal("unbound database reached history API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillsTool, args, true)
	if reads.Load() != 2 || !bindingRemoved.Load() {
		t.Fatal("binding change during history read was not exercised")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	checkArgs := postgresRestoreDrillCheckArgs{App: "alpha", Database: "orders", MaxAge: "7d"}
	check := callTool(t, ctx, client, postgresRestoreDrillCheckTool, checkArgs, false)
	if string(check["passed"]) != "false" || string(check["code"]) != `"restore_drill_failed"` ||
		string(check["last_success_age_seconds"]) != "1.25" {
		t.Fatalf("unexpected freshness verdict: %v", check)
	}
	unknown := checkArgs
	unknown.Database = "other"
	callTool(t, ctx, client, postgresRestoreDrillCheckTool, unknown, true)
	if checks.Load() != 1 {
		t.Fatal("unbound database reached check API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillCheckTool, checkArgs, true)
	if checks.Load() != 2 || !bindingRemoved.Load() {
		t.Fatal("binding change during the check was not exercised")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	planArgs := postgresRestoreDrillPlanArgs{App: "alpha", Database: "orders", ExpectTable: "public.orders"}
	plan := callTool(t, ctx, client, postgresRestoreDrillPlanTool, planArgs, false)
	if string(plan["status"]) != `"blocked"` || string(plan["next_action"]) != `"free_branch_slot"` || plan["command_args"] != nil {
		t.Fatalf("unexpected restore drill plan: %v", plan)
	}
	unboundPlan := planArgs
	unboundPlan.Database = "other"
	callTool(t, ctx, client, postgresRestoreDrillPlanTool, unboundPlan, true)
	if plans.Load() != 1 {
		t.Fatal("unbound database reached plan API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillPlanTool, planArgs, true)
	if plans.Load() != 2 || !bindingRemoved.Load() {
		t.Fatal("binding change during the plan was not exercised")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	scheduleArgs := postgresRestoreDrillScheduleArgs{App: "alpha", Database: "orders"}
	schedule := callTool(t, ctx, client, postgresRestoreDrillScheduleTool, scheduleArgs, false)
	if string(schedule["code"]) != `"restore_drill_branch_limit"` || string(schedule["every_seconds"]) != "86400" {
		t.Fatalf("unexpected restore drill schedule: %v", schedule)
	}
	unboundSchedule := scheduleArgs
	unboundSchedule.Database = "other"
	callTool(t, ctx, client, postgresRestoreDrillScheduleTool, unboundSchedule, true)
	if schedules.Load() != 1 {
		t.Fatal("unbound database reached schedule API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillScheduleTool, scheduleArgs, true)
	if schedules.Load() != 2 || !bindingRemoved.Load() {
		t.Fatal("binding change during the schedule read was not exercised")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	backup := callTool(t, ctx, client, postgresBackupVerificationTool, scheduleArgs, false)
	if string(backup["verified_latest"]) != "true" || backup["last_delivered_at"] == nil || backup["last_passed"] == nil {
		t.Fatalf("backup status omitted the recovery receipt: %v", backup)
	}
	callTool(t, ctx, client, postgresBackupVerificationTool, unboundSchedule, true)
	if backupReads.Load() != 1 {
		t.Fatal("unbound database reached backup verification status API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresBackupVerificationTool, scheduleArgs, true)
	if backupReads.Load() != 2 || !bindingRemoved.Load() {
		t.Fatal("backup status did not recheck binding consent")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	backupCheckArgs := postgresBackupCheckArgs{App: "alpha", Database: "orders", MaxAge: "24h"}
	backupVerdict := callTool(t, ctx, client, postgresBackupCheckTool, backupCheckArgs, false)
	var backupAction api.ManagedPostgresRecoveryAction
	if err := json.Unmarshal(backupVerdict["action"], &backupAction); err != nil ||
		string(backupVerdict["passed"]) != "false" || string(backupVerdict["code"]) != `"backup_verification_missing"` ||
		!slices.Equal(backupAction.CommandArgs, []string{"gregale", "postgres", "backup", "status", databaseID, "--json"}) {
		t.Fatalf("backup check lost its evidence and follow-up: %v (%v)", backupVerdict, err)
	}
	unboundBackup := backupCheckArgs
	unboundBackup.Database = "other"
	callTool(t, ctx, client, postgresBackupCheckTool, unboundBackup, true)
	if backupChecks.Load() != 1 {
		t.Fatal("unbound database reached the backup check API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresBackupCheckTool, backupCheckArgs, true)
	if backupChecks.Load() != 2 || !bindingRemoved.Load() {
		t.Fatal("backup check did not recheck binding consent")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	briefArgs := postgresRecoveryStatusArgs{App: "alpha", Database: "orders"}
	brief := callTool(t, ctx, client, postgresRecoveryStatusTool, briefArgs, false)
	var action api.ManagedPostgresRecoveryAction
	want := []string{"gregale", "postgres", "restore-drill-status", databaseID, runID, "--json"}
	if err := json.Unmarshal(brief["action"], &action); err != nil || action.RunID != runID ||
		action.Code != "inspect_restore_drill_run" || !slices.Equal(action.CommandArgs, want) {
		t.Fatalf("brief lost the failed run and exact follow-up: %v (%v)", brief, err)
	}
	outside := briefArgs
	outside.Project, outside.Environment = "shop", "production"
	callTool(t, ctx, client, postgresRecoveryStatusTool, outside, true)
	outside = briefArgs
	outside.Database = "unbound"
	callTool(t, ctx, client, postgresRecoveryStatusTool, outside, true)
	if briefs.Load() != 1 {
		t.Fatal("status API was called for a target outside consent")
	}
	briefResolved.Store(true)
	brief = callTool(t, ctx, client, postgresRecoveryStatusTool, briefArgs, false)
	var db api.ManagedPostgresRecoveryItem
	if err := json.Unmarshal(brief["database"], &db); err != nil || db.Status != "passed" ||
		db.Evidence == nil || db.Evidence.LastSuccess == nil || db.Evidence.LastSuccess.RunID != successID ||
		len(db.Alerts) != 1 || db.Alerts[0].Resolution != "verified" || brief["action"] != nil {
		t.Fatalf("brief lost passing evidence or the resolved alert: %v (%v)", brief, err)
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRecoveryStatusTool, briefArgs, true)
	if briefs.Load() != 3 || !bindingRemoved.Load() {
		t.Fatal("recovery brief did not recheck binding consent after reading status")
	}
}
