package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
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
	const revision = "ac13d61e-e9e1-4c78-bb00-a384b6d29dad"
	const replacementPreviewPath = "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/schedule/preview-update"
	var reads atomic.Int32
	var checks atomic.Int32
	var missingScheduledEvidence atomic.Bool
	var plans, schedules, backupReads, backupChecks atomic.Int32
	var replacementPreviews atomic.Int32
	var briefs atomic.Int32
	var bindingRemoved, removeAfterRead atomic.Bool
	var briefResolved atomic.Bool
	var usePolicyPlan, mismatchPlanDatabase, setupPlanMode atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && !(r.Method == http.MethodPost && r.URL.Path == replacementPreviewPath) {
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
			query := r.URL.Query()
			if query.Get("max_age") != "168h0m0s" {
				t.Errorf("check age limit missing: %s", r.URL.RawQuery)
			}
			if query.Has("expected_schedule_revision") || query.Has("schedule_revision") {
				t.Errorf("a pin should use the existing evidence read: %s", r.URL.RawQuery)
			}
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			at := time.Now().UTC()
			checkedAt, age := at.Add(-1250*time.Millisecond), 1.25
			if query.Get("require_scheduled_checks") == "true" {
				if missingScheduledEvidence.Load() {
					_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillCheck{
						SourceDatabaseID: databaseID, EvaluatedAt: at, MaxAgeSeconds: 7 * 24 * 3600,
						Status: "missing", Code: "restore_drill_evidence_missing", ScheduleRevision: revision, RequireScheduledChecks: true,
					})
					return
				}
				_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillCheck{
					SourceDatabaseID: databaseID, EvaluatedAt: at, MaxAgeSeconds: 7 * 24 * 3600,
					Status: "passed", Passed: true, Code: "restore_drill_fresh", ScheduleRevision: revision, RequireScheduledChecks: true,
					LatestAttempt: &api.ManagedPostgresRestoreDrillRun{RunID: successID, SourceDatabaseID: databaseID,
						Status: "passed", Step: "complete", ScheduleRevision: revision, CheckedAt: &checkedAt,
						CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "orders_marker", Status: "passed"}},
					},
				})
				return
			}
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
			plan := api.ManagedPostgresRestoreDrillPlan{
				SourceDatabaseID: databaseID, Status: "blocked", Code: "restore_drill_branch_limit", EvaluatedAt: time.Now().UTC(),
				ExpectTable: "public.orders", CopyTTLSeconds: 7200, Billing: "standard_branch_usage", NextAction: "free_branch_slot",
				BranchCapacity: &api.ManagedPostgresRestoreDrillBranchCapacity{Limit: 1, Used: 1, Available: 0},
			}
			if usePolicyPlan.Load() {
				point := plan.EvaluatedAt.Add(-2 * time.Second)
				plan.Status, plan.Code, plan.NextAction = "unknown", "restore_history_bounds_unverified", "verify_restore_point"
				plan.PointInTime = &point
				plan.BranchCapacity = &api.ManagedPostgresRestoreDrillBranchCapacity{Limit: 1, Available: 1}
				plan.VerificationCommandArgs = plan.StartCommandArgs("", runID)
				if mismatchPlanDatabase.Load() {
					plan.VerificationCommandArgs[3] = successID
				}
			}
			_ = json.NewEncoder(w).Encode(plan)
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/schedule":
			schedules.Add(1)
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			if setupPlanMode.Load() {
				_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillSchedule{
					SourceDatabaseID: databaseID, Status: "disabled", Code: "restore_drill_schedule_disabled",
					NextAction: "set_schedule", Billing: "standard_branch_usage",
				})
				return
			}
			due := time.Now().UTC()
			retry := due.Add(5 * time.Minute)
			schedule := api.ManagedPostgresRestoreDrillSchedule{
				SourceDatabaseID: databaseID, Enabled: true, Status: "blocked", Code: "restore_drill_branch_limit",
				NextAction: "free_branch_slot", Billing: "standard_branch_usage", EverySeconds: 86400, NextDueAt: &due, RetryAt: &retry,
				ScheduleRevision: revision, CheckNames: []string{"orders_marker"},
			}
			if raw := r.URL.Query().Get("every_seconds"); raw != "" {
				if raw != "43200" {
					t.Errorf("unexpected preview cadence %s", raw)
				}
				every := 43200
				edit := api.UpdateManagedPostgresRestoreDrillScheduleRequest{EverySeconds: &every}
				schedule.UpdatePreview = &api.ManagedPostgresRestoreDrillScheduleUpdatePreview{
					EverySeconds: every, NextDueAt: due.Add(12 * time.Hour), CheckNames: schedule.CheckNames,
					ChangesRevision: true, StrictEvidence: "fresh_run_required", ApplyCommandArgs: edit.CommandArgs(databaseID, "", revision),
				}
			}
			_ = json.NewEncoder(w).Encode(schedule)
		case replacementPreviewPath:
			replacementPreviews.Add(1)
			var edit api.UpdateManagedPostgresRestoreDrillScheduleRequest
			if err := json.NewDecoder(r.Body).Decode(&edit); err != nil || r.Method != http.MethodPost ||
				len(edit.Checks) != 1 || edit.Checks[0].KeyValue != "private-replacement-marker" ||
				r.URL.RawQuery != "" || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("invalid metadata-only replacement preview: %v", err)
				http.NotFound(w, r)
				return
			}
			if removeAfterRead.Load() {
				bindingRemoved.Store(true)
			}
			due := time.Now().UTC()
			schedule := api.ManagedPostgresRestoreDrillSchedule{
				SourceDatabaseID: databaseID, Enabled: true, Status: "scheduled", Code: "restore_drill_schedule_active",
				NextAction: "wait_for_schedule", Billing: "standard_branch_usage", EverySeconds: 86400, NextDueAt: &due,
				ScheduleRevision: revision, CheckNames: []string{"orders_marker"},
			}
			schedule.UpdatePreview = &api.ManagedPostgresRestoreDrillScheduleUpdatePreview{
				EverySeconds: 86400, NextDueAt: due.Add(24 * time.Hour), CheckNames: schedule.CheckNames,
				ChangesRevision: true, StrictEvidence: "fresh_run_required",
				ReviewDigest: edit.ChecksReviewDigest(databaseID, revision), ApplyCommandArgs: edit.CommandArgs(databaseID, "", revision),
				CheckChanges: &api.ManagedPostgresRestoreDrillCheckChanges{Modified: []string{"orders_marker"}},
			}
			_ = json.NewEncoder(w).Encode(schedule)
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
				Alerts: []api.ManagedPostgresRecoveryAlert{{RunID: runID, Condition: "failed", EmailStatus: "sent",
					ScheduledChecks: true, ScheduleRevision: revision, FailedCheckNames: []string{"orders_marker"}}},
			}
			item.Alerts[0].ScheduledAction = item.Alerts[0].FollowUpAction(databaseID, "")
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
	pinned := checkArgs
	pinned.ExpectedScheduleRevision = revision
	callTool(t, ctx, client, postgresRestoreDrillCheckTool, pinned, true)
	if checks.Load() != 2 {
		t.Fatal("pin without scheduled checks reached the API")
	}
	pinned.RequireScheduledChecks = true
	check = callTool(t, ctx, client, postgresRestoreDrillCheckTool, pinned, false)
	if string(check["passed"]) != "true" || string(check["expected_schedule_revision"]) != `"`+revision+`"` ||
		string(check["observed_schedule_revision"]) != `"`+revision+`"` || check["latest_attempt"] == nil {
		t.Fatalf("matching pinned freshness verdict: %v", check)
	}
	pinned.ExpectedScheduleRevision = runID
	check = callTool(t, ctx, client, postgresRestoreDrillCheckTool, pinned, false)
	if string(check["passed"]) != "false" || string(check["code"]) != `"restore_drill_schedule_revision_changed"` ||
		string(check["expected_schedule_revision"]) != `"`+runID+`"` ||
		string(check["observed_schedule_revision"]) != `"`+revision+`"` || check["latest_attempt"] != nil {
		t.Fatalf("passing evidence for a different revision was not blocked: %v", check)
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillCheckTool, pinned, true)
	if checks.Load() != 5 || !bindingRemoved.Load() {
		t.Fatal("binding change during the pinned read did not fence the verdict")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	missingScheduledEvidence.Store(true)
	check = callTool(t, ctx, client, postgresRestoreDrillCheckTool, pinned, false)
	if check["verify_command_args"] != nil {
		t.Fatalf("revision mismatch offered a verification command: %v", check)
	}
	pinned.ExpectedScheduleRevision = revision
	check = callTool(t, ctx, client, postgresRestoreDrillCheckTool, pinned, false)
	var verifyArgs []string
	if err := json.Unmarshal(check["verify_command_args"], &verifyArgs); err != nil || !slices.Equal(verifyArgs, []string{
		"gregale", "postgres", "drill", "schedule", "verify", databaseID,
		"--schedule-revision", revision, "--max-age", "168h0m0s", "--json",
	}) {
		t.Fatalf("missing evidence omitted the pinned operator handoff: %v (%v)", check, err)
	}
	missingScheduledEvidence.Store(false)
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
	usePolicyPlan.Store(true)
	plan = callTool(t, ctx, client, postgresRestoreDrillPlanTool, planArgs, false)
	var policy api.ManagedPostgresRestoreDrillPlan
	rawPlan, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawPlan, &policy); err != nil || !policy.CanVerifyPolicyPoint() ||
		len(policy.CommandArgs) != 0 || !slices.Equal(policy.VerificationCommandArgs, policy.StartCommandArgs("", runID)) {
		t.Fatalf("unexpected verification plan: %v (%v)", plan, err)
	}
	mismatchPlanDatabase.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillPlanTool, planArgs, true)
	scheduleArgs := postgresRestoreDrillScheduleArgs{App: "alpha", Database: "orders"}
	schedule := callTool(t, ctx, client, postgresRestoreDrillScheduleTool, scheduleArgs, false)
	if string(schedule["code"]) != `"restore_drill_branch_limit"` || string(schedule["every_seconds"]) != "86400" {
		t.Fatalf("unexpected restore drill schedule: %v", schedule)
	}
	previewArgs := scheduleArgs
	previewArgs.PreviewEvery = "12h"
	schedule = callTool(t, ctx, client, postgresRestoreDrillScheduleTool, previewArgs, false)
	var preview api.ManagedPostgresRestoreDrillScheduleUpdatePreview
	if err := json.Unmarshal(schedule["update_preview"], &preview); err != nil || preview.EverySeconds != 43200 ||
		!preview.ChangesRevision || !slices.Equal(preview.CheckNames, []string{"orders_marker"}) ||
		!slices.Equal(preview.ApplyCommandArgs, []string{"gregale", "postgres", "drill", "schedule", "update", databaseID,
			"--schedule-revision", revision, "--every", "12h0m0s", "--json"}) {
		t.Fatalf("schedule preview omitted the retained checks or exact apply: %v (%v)", schedule, err)
	}
	unboundSchedule := scheduleArgs
	unboundSchedule.Database = "other"
	callTool(t, ctx, client, postgresRestoreDrillScheduleTool, unboundSchedule, true)
	if schedules.Load() != 2 {
		t.Fatal("unbound database reached schedule API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillScheduleTool, previewArgs, true)
	if schedules.Load() != 3 || !bindingRemoved.Load() {
		t.Fatal("binding change during the schedule read was not exercised")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	replacementArgs := scheduleArgs
	replacementArgs.PreviewChecks = []api.ManagedPostgresRestoreDrillRowCheck{{
		Name: "orders_marker", Kind: api.RestoreDrillRowExists, Table: "public.orders", KeyColumn: "id", KeyValue: "private-replacement-marker",
	}}
	replacementArgs.ChecksFile = "./reviewed checks.json"
	schedule = callTool(t, ctx, client, postgresRestoreDrillScheduleTool, replacementArgs, false)
	preview = api.ManagedPostgresRestoreDrillScheduleUpdatePreview{}
	if err := json.Unmarshal(schedule["update_preview"], &preview); err != nil ||
		preview.CheckChanges == nil || !slices.Equal(preview.CheckChanges.Modified, []string{"orders_marker"}) ||
		!slices.Contains(preview.ApplyCommandArgs, replacementArgs.ChecksFile) ||
		strings.Contains(string(schedule["update_preview"]), "private-replacement-marker") {
		t.Fatalf("replacement preview omitted the redacted diff or local path: %v (%v)", schedule, err)
	}
	unboundReplacement := replacementArgs
	unboundReplacement.Database = "other"
	callTool(t, ctx, client, postgresRestoreDrillScheduleTool, unboundReplacement, true)
	if replacementPreviews.Load() != 1 {
		t.Fatal("unbound replacement reached schedule API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillScheduleTool, replacementArgs, true)
	if replacementPreviews.Load() != 2 || !bindingRemoved.Load() {
		t.Fatal("binding revocation did not fence the replacement preview")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	setupPlanMode.Store(true)
	mismatchPlanDatabase.Store(false)
	setupArgs := postgresRestoreDrillSchedulePlanArgs{
		App: "alpha", Database: "orders", Every: "24h", MaxAge: "48h", ExpectTable: "public.orders",
		Checks: []api.ManagedPostgresRestoreDrillRowCheck{{
			Name: "orders_marker", Kind: api.RestoreDrillRowExists, Table: "public.orders", KeyColumn: "id", KeyValue: "private-setup-marker",
		}},
	}
	setupResult := callTool(t, ctx, client, postgresRestoreDrillSchedulePlanTool, setupArgs, false)
	setupJSON, err := json.Marshal(setupResult)
	if err != nil {
		t.Fatal(err)
	}
	var setup api.ManagedPostgresRestoreDrillScheduleSetupPlan
	if err := json.Unmarshal(setupJSON, &setup); err != nil || setup.Status != "ready" || !setup.CanRunImmediately ||
		!slices.Equal(setup.CheckNames, []string{"orders_marker"}) || len(setup.Steps) != 3 ||
		!slices.Contains(setup.Steps[0].CommandArgsTemplate, "--create-only") || strings.Contains(string(setupJSON), "private-setup-marker") {
		t.Fatalf("setup preview omitted policy-only readiness or exposed the manifest: %s (%v)", setupJSON, err)
	}
	beforeSetupReads := schedules.Load()
	unboundSetup := setupArgs
	unboundSetup.Database = "other"
	callTool(t, ctx, client, postgresRestoreDrillSchedulePlanTool, unboundSetup, true)
	if schedules.Load() != beforeSetupReads {
		t.Fatal("unbound database reached the schedule setup API")
	}
	removeAfterRead.Store(true)
	callTool(t, ctx, client, postgresRestoreDrillSchedulePlanTool, setupArgs, true)
	if !bindingRemoved.Load() {
		t.Fatal("schedule setup did not recheck binding consent")
	}
	bindingRemoved.Store(false)
	removeAfterRead.Store(false)
	setupPlanMode.Store(false)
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
	var db api.ManagedPostgresRecoveryItem
	wantScheduled := []string{"gregale", "postgres", "drill", "status", databaseID, runID, "--json"}
	if err := json.Unmarshal(brief["database"], &db); err != nil || len(db.Alerts) != 1 ||
		!db.Alerts[0].ScheduledChecks || db.Alerts[0].ScheduleRevision != revision || db.Alerts[0].RunID != runID ||
		!slices.Equal(db.Alerts[0].FailedCheckNames, []string{"orders_marker"}) ||
		db.Alerts[0].ScheduledAction == nil || !slices.Equal(db.Alerts[0].ScheduledAction.CommandArgs, wantScheduled) {
		t.Fatalf("brief lost the scheduled alert evidence or follow-up: %v (%v)", brief, err)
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
	db = api.ManagedPostgresRecoveryItem{}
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

func TestPostgresRestoreSwitchPreviewRechecksBindingConsent(t *testing.T) {
	base := newLocalFixture(t, true, "")
	base.app.ID = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
	fixture := &queryFixture{operationFixture: &operationFixture{base: base, revision: 1, values: map[string]string{}}}
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const point = "2026-12-13T10:00:00Z"
	var previewCount atomic.Int32
	var removeDuringPreview, removed atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/v1/apps/alpha/resource-inventory":
			items := []api.AppResourceInventoryItem{}
			if !removed.Load() {
				items = append(items, api.AppResourceInventoryItem{
					ID: databaseID, AppID: base.app.ID, Scope: api.DefaultEnvScope, Name: "orders", Region: "test", State: "ready", PostgresMajor: 17,
					Binding: &api.AppResourceInventoryBinding{ID: "binding-1", DatabaseID: databaseID, AppID: base.app.ID,
						Scope: api.DefaultEnvScope, Access: "read_write", State: "ready", EnvironmentKey: "DATABASE_URL"},
				})
			}
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{
				SchemaVersion: 1, AppID: base.app.ID, Scope: api.DefaultEnvScope, Kind: "databases", Limit: 100,
				Total: int64(len(items)), GeneratedAt: time.Now(), Items: items,
			})
		case "/v1/apps/alpha/database-switches/restore-preview":
			previewCount.Add(1)
			q := r.URL.Query()
			if q.Get("database_id") != databaseID || q.Get("scope") != api.DefaultEnvScope || q.Get("point_in_time") != point || q.Get("name") != "orders-candidate" {
				t.Errorf("unexpected restore-preview inputs: %s", r.URL.RawQuery)
			}
			if removeDuringPreview.Load() {
				removed.Store(true)
			}
			_ = json.NewEncoder(w).Encode(api.DatabaseRestoreSwitchPreview{
				App: "alpha", AppID: base.app.ID, Scope: api.DefaultEnvScope,
				SourceDatabase: api.ReleaseDatabaseRef{ID: databaseID, Name: "orders"},
				TargetName:     "orders-candidate", PointInTime: point, Status: "blocked",
				Code: "restore_switch_target_exists", Detail: "A database already uses the requested name.",
				OtherAppCount: 1, OtherAppNames: []string{"other-app"},
				Bindings: []api.DatabaseRestoreSwitchBinding{},
			})
		default:
			fixture.serve(w, r)
		}
	}))
	defer backend.Close()
	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}, agentKey: true,
		Capabilities: []string{api.ScopeAppsRead, api.ScopeManagedPostgresRead}, Environments: &EnvironmentConsent{}}
	client, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	args := postgresRestoreSwitchPreviewArgs{App: "alpha", Database: "orders", TargetName: "orders-candidate", PointInTime: point}
	got := callTool(t, ctx, client, postgresRestoreSwitchPreviewTool, args, false)
	if string(got["code"]) != `"restore_switch_target_exists"` || got["plan_hash"] != nil ||
		got["other_app_names"] != nil || string(got["other_app_count"]) != "1" {
		t.Fatalf("unexpected preview: %v", got)
	}
	unbound := args
	unbound.Database = "another-db"
	callTool(t, ctx, client, postgresRestoreSwitchPreviewTool, unbound, true)
	if previewCount.Load() != 1 {
		t.Fatal("the unbound database reached the preview endpoint")
	}
	removeDuringPreview.Store(true)
	callTool(t, ctx, client, postgresRestoreSwitchPreviewTool, args, true)
	if previewCount.Load() != 2 || !removed.Load() {
		t.Fatal("the preview did not exercise concurrent binding removal")
	}
}
