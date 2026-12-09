package api

import (
	"net/url"
	"reflect"
)

const (
	PreviewProjectBackupScheduleRecoveryTool = "gregale_preview_project_postgres_backup_schedule_recovery"
	GetProjectBackupScheduleRecoveryTool     = "gregale_get_project_postgres_backup_schedule_recovery"

	BackupScheduleRecoveryPreviewStep = "preview_schedule_recovery"
	BackupScheduleRecoveryPollStep    = "poll_schedule_recovery"
	BackupScheduleRecoveryInspectStep = "inspect_schedule_recovery_failure"
	BackupScheduleRecoveryRecheckStep = "recheck_promotion_backup_gates"
)

// BackupScheduleRecoveryNextStep points to a read for the exact reviewed plan.
type BackupScheduleRecoveryNextStep struct {
	Code        string                              `json:"code"`
	APIPath     string                              `json:"api_path"`
	CommandArgs []string                            `json:"command_args"`
	MCPTool     string                              `json:"mcp_tool,omitempty"`
	MCPArgs     *BackupScheduleRecoveryNextStepArgs `json:"mcp_args,omitempty"`
}

type BackupScheduleRecoveryNextStepArgs struct {
	Project        string `json:"project"`
	PlanID         string `json:"plan_id"`
	Database       string `json:"database"`
	CheckPromotion bool   `json:"check_promotion,omitempty"`
}

// NextRecoveryStep uses the linked receipt to choose the next read. The caller
// supplies preview eligibility from its current project and storage permissions.
func (r ProjectBackupScheduleFirstRun) NextRecoveryStep(org string, receipt *BackupScheduleRecoveryReceipt, canPreview bool) *BackupScheduleRecoveryNextStep {
	if receipt == nil || !receipt.valid() || !r.RetryableDeliveryFailure() || !validEnvironmentBackupUUID(r.ScheduleRevision) ||
		!validEnvironmentBackupUUID(r.PlanID) || !validEnvironmentBackupUUID(r.DatabaseID) ||
		!ValidProjectSlug(r.Project) || org != "" && ValidateOrgSlug(org) != "" {
		return nil
	}
	scope := ProjectBackupScheduleRecoveryScope{Project: r.Project, PlanID: r.PlanID, DatabaseID: r.DatabaseID}
	step := BackupScheduleRecoveryNextStep{
		MCPTool: GetProjectBackupScheduleRecoveryTool,
		MCPArgs: &BackupScheduleRecoveryNextStepArgs{Project: r.Project, PlanID: r.PlanID, Database: r.DatabaseID},
	}
	suffix := "/recovery-status"
	args := scope.recoveryCommand(org)
	query := url.Values{"database": {r.DatabaseID}}
	switch receipt.Status {
	case BackupScheduleRecoveryNotStarted:
		if !canPreview {
			return nil
		}
		suffix = "/recovery-preview"
		step.Code, step.MCPTool = BackupScheduleRecoveryPreviewStep, PreviewProjectBackupScheduleRecoveryTool
	case BackupScheduleRecoveryInProgress:
		step.Code, args = BackupScheduleRecoveryPollStep, append(args, "--status")
	case BackupScheduleRecoveryFailed:
		step.Code, args = BackupScheduleRecoveryInspectStep, append(args, "--status")
	case BackupScheduleRecoveryVerified:
		step.Code, args = BackupScheduleRecoveryRecheckStep, append(args, "--status", "--check-promotion")
		step.MCPArgs.CheckPromotion = true
		query.Set("check_promotion", "true")
	default:
		return nil
	}
	step.APIPath = recoverySchedulePath(r.Project, r.PlanID, org) + suffix + "?" + query.Encode()
	step.CommandArgs = append(args, "--json")
	return &step
}

func (r ProjectBackupScheduleFirstRun) validRecoveryMetadata(org string, receipt *BackupScheduleRecoveryReceipt, step *BackupScheduleRecoveryNextStep) bool {
	if receipt != nil && (!r.RetryableDeliveryFailure() || !receipt.valid() || !validEnvironmentBackupUUID(r.ScheduleRevision)) {
		return false
	}
	return step == nil || reflect.DeepEqual(step, r.NextRecoveryStep(org, receipt, step.Code == BackupScheduleRecoveryPreviewStep))
}
