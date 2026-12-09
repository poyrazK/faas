package api

import (
	"slices"
	"testing"
	"time"
)

func TestProjectEnvironmentBackupNextSteps(t *testing.T) {
	delivered := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		status, runState, runArchive, deliveryCode, kind, failureCode string
		followRun                                                     bool
	}{
		{"pending", "restoring", "current", "", "wait_for_verification", "", true},
		{"pending", "cleaning_up", "old", "", "wait_for_automatic_verification", "", false},
		{"pending", "passed", "current", "", "wait_for_automatic_verification", "", false},
		{"cleanup_pending", "cleaning_up", "current", "", "wait_for_cleanup", "temporary_target_pending", true},
		{"unverified", "passed", "old", "", "verify_current_archive", "", false},
		{"stale", "passed", "current", "destination_unavailable", "refresh_delivery", "destination_unavailable", true},
		{"failed", "failed", "current", "", "inspect_verification_failure", "archive_restore_failed", true},
		{"missing", "", "", "archive_exceeds_bucket_upload_limit", "inspect_delivery", "archive_exceeds_bucket_upload_limit", false},
		{"unavailable", "", "", "", "inspect_backup_evidence", "", false},
	} {
		t.Run(tt.kind+"/"+tt.runState, func(t *testing.T) {
			check := ManagedPostgresBackupCheck{
				DatabaseID: "orders", LatestArchiveID: "current", Status: tt.status, Code: "backup_reason", LastDeliveredAt: &delivered,
			}
			if tt.runState != "" {
				run := &ManagedPostgresBackupVerification{
					DatabaseID: check.DatabaseID, RunID: "run-one", ArchiveID: tt.runArchive, State: tt.runState, DeliveredAt: delivered,
				}
				switch tt.runState {
				case "passed":
					check.LastPassed = run
					check.LatestRun = run
				case "failed":
					run.ErrorCode = tt.failureCode
					check.LatestRun = run
				case "cleaning_up":
					run.CleanupCode = tt.failureCode
					check.LatestRun = run
				default:
					check.LatestRun = run
				}
			}
			check.Action = check.ReadOnlyAction("commerce")
			bindings := []ProjectPromotionRecoveryBinding{{WorkloadSlug: "checkout"}, {WorkloadSlug: "reporting"}}
			report := ProjectEnvironmentBackupCheckResponse{
				Status: "blocked", InventoryComplete: true, Policy: &ProjectPromotionBackupPolicy{Revision: 1, MaxAgeSeconds: 86400},
				Databases: []ProjectEnvironmentBackupDatabase{{
					BackupCheck: check, Bindings: bindings, DeliveryErrorCode: tt.deliveryCode,
				}},
			}
			steps := report.BackupNextSteps()
			if len(steps) != 1 {
				t.Fatalf("expected one recovery step: %+v", steps)
			}
			step := steps[0]
			args := []string{"gregale", "--org", "commerce", "postgres", "backup", "status", check.DatabaseID}
			if tt.followRun {
				args = append(args, "--run-id", "run-one")
			}
			args = append(args, "--json")
			if step.Kind != tt.kind || step.ReasonCode != check.Code || step.FailureCode != tt.failureCode ||
				step.RetryWhen != "saved_policy_ready" || step.Instruction == "" ||
				step.DatabaseID != check.DatabaseID || step.ArchiveID != check.LatestArchiveID ||
				!slices.Equal(step.Bindings, bindings) || (step.RunID != "") != tt.followRun ||
				step.Action.RunID != step.RunID || !slices.Equal(step.Action.CommandArgs, args) {
				t.Fatalf("unexpected recovery step: %+v (%+v)", step, step.Action)
			}

			report.Policy = nil
			if step := report.BackupNextSteps()[0]; step.RetryWhen != "explicit_check_ready" {
				t.Fatalf("explicit check expected its own readiness criterion: %+v", step)
			}
			report.InventoryComplete = false
			if len(report.BackupNextSteps()) != 0 {
				t.Fatal("incomplete inventory exposed recovery steps")
			}
		})
	}
}

func TestProjectEnvironmentBackupBatchFollowUp(t *testing.T) {
	report := ProjectEnvironmentBackupCheckResponse{
		ProjectSlug: "shop", Environment: "production", InventoryComplete: true,
		Status: "blocked", MaxAgeSource: "policy", MaxAgeSeconds: 86400,
		Policy: &ProjectPromotionBackupPolicy{Revision: 2, MaxAgeSeconds: 86400},
		Databases: []ProjectEnvironmentBackupDatabase{
			{BackupCheck: ManagedPostgresBackupCheck{DatabaseID: "orders", Status: "stale"}, RefreshPlanAvailable: true},
			{BackupCheck: ManagedPostgresBackupCheck{DatabaseID: "orders", Status: "stale"}, RefreshPlanAvailable: true},
			{BackupCheck: ManagedPostgresBackupCheck{DatabaseID: "reports", Status: "stale"}, RefreshPlanAvailable: true},
			{BackupCheck: ManagedPostgresBackupCheck{DatabaseID: "analytics", Status: "cleanup_pending"}},
		},
	}
	report.BatchFollowUp = report.BackupBatchPlanningAction("north-team")
	action := report.BatchFollowUp
	if action == nil || action.EligibleDatabaseCount != 2 || action.MCPTool != PlanEnvironmentPostgresBackupRefreshTool ||
		action.MCPArgs != (ProjectEnvironmentBackupBatchPlanArgs{Project: "shop", Environment: "production"}) ||
		!slices.Equal(action.CommandArgs, []string{"gregale", "--org", "north-team", "environment", "backup-refresh", "plan", "shop", "production", "--json"}) {
		t.Fatalf("incorrect batch action: %+v", action)
	}
	if !report.validBatchFollowUp("north-team") || report.validBatchFollowUp("west-team") {
		t.Fatal("batch action did not use the requested organization")
	}
	report.BatchFollowUp.MCPArgs.Environment = "staging"
	if report.validBatchFollowUp("north-team") {
		t.Fatal("accepted a batch action for another environment")
	}
	report.BatchFollowUp = nil
	if !report.validBatchFollowUp("north-team") {
		t.Fatal("older servers may omit the batch action")
	}
	report.Databases[2].RefreshPlanAvailable = false
	if report.BackupBatchPlanningAction("north-team") != nil {
		t.Fatal("duplicate bindings turned one database into a batch")
	}
	report.Databases[2].RefreshPlanAvailable = true
	report.MaxAgeSource = "explicit"
	if report.BackupBatchPlanningAction("north-team") != nil {
		t.Fatal("an explicit age suggested a saved-policy batch")
	}
	report.MaxAgeSource, report.InventoryComplete = "policy", false
	if report.BackupBatchPlanningAction("north-team") != nil {
		t.Fatal("an incomplete check suggested a batch")
	}
}

func TestProjectEnvironmentProactiveBackupBatchFollowUp(t *testing.T) {
	const orders = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const reports = "61942b2f-7d08-4d07-ac6e-b973fe20dfae"
	report := ProjectEnvironmentBackupCheckResponse{
		ProjectSlug: "shop", Environment: "production", InventoryComplete: true,
		Status: "ready", MaxAgeSource: "policy", MaxAgeSeconds: 86400,
		Policy: &ProjectPromotionBackupPolicy{Revision: 2, MaxAgeSeconds: 86400},
		ActiveAlert: &ProjectEnvironmentBackupAlert{Databases: []ProjectEnvironmentBackupAlertDatabase{{
			DatabaseID: orders, Action: portableBackupReadAction(orders, "north-team", "110d6f54-ef70-4d77-b7de-28c084ab46ce"),
		}}},
	}
	for _, id := range []string{orders, orders, reports} {
		row := ProjectEnvironmentBackupDatabase{
			BackupCheck:    ManagedPostgresBackupCheck{DatabaseID: id, Status: "passed", Passed: true},
			ScheduleTiming: &ProjectEnvironmentBackupScheduleTiming{Code: BackupScheduleStartsAfterExpiry},
		}
		row.ScheduleTiming.FollowUp = report.BackupScheduleFollowUp(row, "north-team", true)
		report.Databases = append(report.Databases, row)
	}
	action := report.ProactiveBackupBatchPlanningAction("north-team")
	report.ProactiveBatchFollowUp = action
	if action == nil || action.Code != "plan_at_risk_backup_refresh_batch" || action.EligibleDatabaseCount != 2 ||
		action.MCPTool != PlanEnvironmentPostgresBackupRefreshTool ||
		action.MCPArgs != (ProjectEnvironmentBackupBatchPlanArgs{Project: "shop", Environment: "production", IncludeAtRisk: true}) ||
		!slices.Equal(action.CommandArgs, []string{"gregale", "--org", "north-team", "environment", "backup-refresh", "plan", "shop", "production", "--include-at-risk", "--json"}) {
		t.Fatalf("incorrect proactive batch action: %+v", action)
	}
	if !report.validProactiveBatchFollowUp("") || report.validProactiveBatchFollowUp("west-team") {
		t.Fatal("proactive batch did not use the organization from the evidence")
	}
	action.MCPArgs.IncludeAtRisk = false
	if report.validProactiveBatchFollowUp("") {
		t.Fatal("accepted a proactive batch without the opt-in")
	}
	report.Databases[2].ScheduleTiming.FollowUp = nil
	if report.ProactiveBackupBatchPlanningAction("north-team") != nil {
		t.Fatal("a duplicate database or a warning without a plan produced a batch")
	}
}
