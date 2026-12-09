package api

import (
	"slices"
	"testing"
	"time"
)

func TestProjectBackupScheduleFirstRunRecoveryFollowUp(t *testing.T) {
	const database = "396cf362-e86b-44b1-827c-44f31c887fb0"
	const verification = "b2892ec8-6449-483d-bc22-706a12acea30"
	const prod = "716dd9a4-963e-4a13-b98d-50971873337f"
	const staging = "d0888152-cad7-422e-b1b9-ed99ebb1e4a2"
	start := time.Date(2026, 12, 3, 4, 15, 0, 0, time.UTC)
	run := ProjectBackupScheduleFirstRun{
		Project: "shop", DatabaseID: database, VerificationRunID: verification, ScheduledAt: &start,
		Scope: BackupScheduleImpactSelectedScope, ReviewedEnvironmentIDs: []string{staging, prod},
		Environments: []ProjectBackupScheduleFirstRunEnvironment{{EnvironmentID: prod}}, MinimumHeadroomSeconds: 1800,
	}
	for _, tc := range []struct {
		status, reason, code string
		canPlan              bool
		args                 []string
	}{
		{"verification_failed", "restore_failed", "inspect_backup_verification", false, []string{"backup", "status", database, "--run-id", verification}},
		{"delivery_failed", "archive_exceeds_bucket_upload_limit", "inspect_backup_destination", true, []string{"backup-schedule", database}},
		{"delivery_failed", "export_unavailable", "plan_backup_refresh", true, []string{"backup", "refresh", database, "--plan"}},
		{"delivery_failed", "export_unavailable", "inspect_backup_schedule", false, []string{"backup-schedule", database}},
		{"delivery_failed", "export_failed", "inspect_backup_schedule", true, []string{"backup-schedule", database}},
		{"superseded", "schedule_replaced", "inspect_backup_schedule", false, []string{"backup-schedule", database}},
		{"missed_headroom", "", "preview_earlier_backup_schedule", false, []string{"backup-schedule", database, "--project", "shop",
			"--plan", "--window", "22:15-04:14", "--min-headroom", "30m0s", "--environment-id", prod, "--environment-id", staging}},
	} {
		run.Status, run.ErrorCode = tc.status, tc.reason
		action := run.RecoveryFollowUp("commerce", tc.canPlan)
		expected := append([]string{"gregale", "--org", "commerce", "postgres"}, tc.args...)
		expected = append(expected, "--json")
		if action == nil || action.Code != tc.code || !slices.Equal(action.CommandArgs, expected) {
			t.Fatalf("%s/%s: follow-up %+v, want %s %v", tc.status, tc.reason, action, tc.code, expected)
		}
		if tc.status == "missed_headroom" {
			if action.MCPTool != RecommendProjectPostgresBackupScheduleTool || action.MCPArgs == nil ||
				action.MCPArgs.WindowUTC != "22:15-04:14" || action.MCPArgs.MinimumHeadroomSeconds != 1800 ||
				!slices.Equal(action.MCPArgs.EnvironmentIDs, []string{prod, staging}) {
				t.Fatalf("preview lost the reviewed scope or margin: %+v", action.MCPArgs)
			}
		} else if action.MCPTool != "" || action.MCPArgs != nil {
			t.Fatalf("unexpected MCP action for %s: %+v", tc.status, action)
		}
	}
	if !slices.Equal(run.ReviewedEnvironmentIDs, []string{staging, prod}) {
		t.Fatal("building the preview mutated the reviewed selectors")
	}
	for _, status := range []string{"met_headroom", "not_applied", "verifying"} {
		run.Status = status
		if action := run.RecoveryFollowUp("", true); action != nil {
			t.Fatalf("%s produced a recovery action: %+v", status, action)
		}
	}
}

func TestProjectBackupScheduleRecoveryNextStep(t *testing.T) {
	const plan = "716dd9a4-963e-4a13-b98d-50971873337f"
	const database = "396cf362-e86b-44b1-827c-44f31c887fb0"
	const operation = "b2892ec8-6449-483d-bc22-706a12acea30"
	const revision = "d0888152-cad7-422e-b1b9-ed99ebb1e4a2"
	start := time.Date(2026, 12, 4, 5, 1, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	run := ProjectBackupScheduleFirstRun{PlanID: plan, Project: "shop", DatabaseID: database,
		Status: "delivery_failed", ErrorCode: "export_unavailable", ScheduleRevision: revision}
	notStarted := BackupScheduleRecoveryReceipt{Status: BackupScheduleRecoveryNotStarted}
	inProgress := BackupScheduleRecoveryReceipt{Status: BackupScheduleRecoveryInProgress,
		OperationID: operation, StartedAt: &start, RefreshState: "verifying"}
	failed := BackupScheduleRecoveryReceipt{Status: BackupScheduleRecoveryFailed, OperationID: operation,
		StartedAt: &start, FinishedAt: &end, RefreshState: "failed", ErrorCode: "restore_failed"}
	verified := BackupScheduleRecoveryReceipt{Status: BackupScheduleRecoveryVerified, OperationID: operation,
		StartedAt: &start, FinishedAt: &end, RefreshState: "passed", ArchiveID: database, VerificationRunID: revision}
	prefix := "/v1/orgs/commerce/projects/shop/backup-schedule-changes/" + plan
	for _, tc := range []struct {
		receipt          BackupScheduleRecoveryReceipt
		canPreview       bool
		code, path, tool string
		flags            []string
		checkPromotion   bool
	}{
		{notStarted, true, BackupScheduleRecoveryPreviewStep, "/recovery-preview?database=" + database,
			PreviewProjectBackupScheduleRecoveryTool, nil, false},
		{inProgress, false, BackupScheduleRecoveryPollStep, "/recovery-status?database=" + database,
			GetProjectBackupScheduleRecoveryTool, []string{"--status"}, false},
		{failed, false, BackupScheduleRecoveryInspectStep, "/recovery-status?database=" + database,
			GetProjectBackupScheduleRecoveryTool, []string{"--status"}, false},
		{verified, false, BackupScheduleRecoveryRecheckStep, "/recovery-status?check_promotion=true&database=" + database,
			GetProjectBackupScheduleRecoveryTool, []string{"--status", "--check-promotion"}, true},
	} {
		step := run.NextRecoveryStep("commerce", &tc.receipt, tc.canPreview)
		args := append([]string{"gregale", "--org", "commerce", "postgres", "backup-schedule-recovery", database, "--project", "shop", "--plan-id", plan}, tc.flags...)
		args = append(args, "--json")
		if step == nil || step.Code != tc.code || step.APIPath != prefix+tc.path || !slices.Equal(step.CommandArgs, args) ||
			step.MCPTool != tc.tool || step.MCPArgs == nil || *step.MCPArgs != (BackupScheduleRecoveryNextStepArgs{
			Project: "shop", PlanID: plan, Database: database, CheckPromotion: tc.checkPromotion,
		}) || !run.validRecoveryMetadata("commerce", &tc.receipt, step) {
			t.Fatalf("receipt %s produced the wrong next step: %+v", tc.receipt.Status, step)
		}
		step.MCPArgs.PlanID = revision
		if run.validRecoveryMetadata("commerce", &tc.receipt, step) {
			t.Fatalf("client accepted an action for a different plan: %+v", step)
		}
	}
	if run.NextRecoveryStep("", &notStarted, false) != nil || run.NextRecoveryStep("", nil, true) != nil {
		t.Fatal("preview action was offered without permission or recorded recovery state")
	}
	run.ErrorCode = "archive_exceeds_bucket_upload_limit"
	if run.NextRecoveryStep("", &notStarted, true) != nil {
		t.Fatal("a permanent delivery failure produced a recovery action")
	}
}
