package api

// ProjectEnvironmentBackupNextStep is read-only guidance for one blocked
// database in the destination's backup check.
type ProjectEnvironmentBackupNextStep struct {
	Kind        string                            `json:"kind"`
	ReasonCode  string                            `json:"reason_code"`
	Instruction string                            `json:"instruction"`
	RetryWhen   string                            `json:"retry_when"`
	DatabaseID  string                            `json:"database_id"`
	ArchiveID   string                            `json:"archive_id,omitempty"`
	RunID       string                            `json:"run_id,omitempty"`
	FailureCode string                            `json:"failure_code,omitempty"`
	Bindings    []ProjectPromotionRecoveryBinding `json:"bindings"`
	Action      *ManagedPostgresRecoveryAction    `json:"action"`
	FollowUp    *ProjectEnvironmentBackupFollowUp `json:"follow_up,omitempty"`
}

// Recognize the public codes written by the scheduled backup worker.
func IsProjectBackupDeliveryFailureCode(code string) bool {
	switch code {
	case "run_deadline_exceeded", "destination_unavailable", "export_unavailable", "export_expired", "export_failed",
		"source_unavailable", "archive_unavailable", "archive_exceeds_bucket_upload_limit", "delivery_failed":
		return true
	default:
		return false
	}
}

// BackupNextSteps projects guidance from the same evidence as the verdict.
// Read-only command arguments retain the database and organization scope.
func (r ProjectEnvironmentBackupCheckResponse) BackupNextSteps() []ProjectEnvironmentBackupNextStep {
	if !r.InventoryComplete || r.Status != "blocked" {
		return nil
	}
	retryWhen := "explicit_check_ready"
	if r.Policy != nil && r.Policy.MaxAgeSeconds > 0 {
		retryWhen = "saved_policy_ready"
	}
	var steps []ProjectEnvironmentBackupNextStep
	for _, database := range r.Databases {
		if !database.BackupCheck.Passed {
			step := backupNextStep(database, retryWhen)
			if org, ok := backupReadActionOrganization(database.BackupCheck.Action, ""); ok {
				step.FollowUp = r.backupRefreshFollowUp(database, org)
			}
			steps = append(steps, step)
		}
	}
	return steps
}

func backupNextStep(row ProjectEnvironmentBackupDatabase, retryWhen string) ProjectEnvironmentBackupNextStep {
	check := row.BackupCheck
	step := ProjectEnvironmentBackupNextStep{
		ReasonCode: check.Code, RetryWhen: retryWhen, DatabaseID: check.DatabaseID,
		ArchiveID: check.LatestArchiveID, Bindings: row.Bindings, Action: check.Action,
	}
	run := check.LatestRun
	if check.Status == "stale" {
		run = check.LastPassed
	}
	if !check.matchesDelivery(run) || check.Status == "pending" && run.Done() {
		run = nil
	}
	if run != nil {
		step.RunID = run.RunID
		org, _ := backupReadActionOrganization(check.Action, "")
		step.Action = portableBackupReadAction(check.DatabaseID, org, run.RunID)
	}
	switch check.Status {
	case "pending":
		step.Kind, step.Instruction = "wait_for_automatic_verification", "Follow the current archive until automatic verification starts, then wait for the run and cleanup to pass."
		if run != nil {
			step.Kind, step.Instruction = "wait_for_verification", "Follow this verification run until the archive check and temporary database cleanup pass."
		}
	case "cleanup_pending":
		step.Kind, step.Instruction = "wait_for_cleanup", "Follow this run until temporary database cleanup finishes and the receipt reports passed."
		if run != nil {
			step.FailureCode = run.CleanupCode
		}
	case "unverified":
		step.Kind, step.Instruction = "verify_current_archive", "Have a PostgreSQL operator verify the current archive, then check its original capture age after verification and cleanup pass."
	case "stale":
		step.Kind, step.Instruction = "refresh_delivery", "Arrange a fresh delivery through the backup schedule and confirm the replacement archive passes verification and cleanup."
		step.FailureCode = row.DeliveryErrorCode
		if step.FailureCode != "" {
			step.Instruction = backupDeliveryInspection(step.FailureCode) + " Then confirm a fresh delivery passes verification and cleanup."
		}
	case "failed":
		step.Kind, step.Instruction = "inspect_verification_failure", "Inspect the failed run and fix its verification or cleanup error. Check that the current archive has a passing receipt."
		if run != nil {
			step.FailureCode = run.ErrorCode
			if step.FailureCode == "" {
				step.FailureCode = run.CleanupCode
			}
		}
	case "missing":
		step.Kind, step.Instruction = "inspect_delivery", "Check the backup schedule and confirm a successful delivery, then verify the archive."
		step.FailureCode = row.DeliveryErrorCode
		if step.FailureCode != "" {
			step.Instruction = backupDeliveryInspection(step.FailureCode) + " Then confirm a successful delivery and verify the archive."
		}
	default:
		step.Kind, step.Instruction = "inspect_backup_evidence", "Inspect the backup status and confirm that the current delivery has usable verification and capture evidence."
		if check.Code == "backup_database_retiring" {
			step.Instruction = "Review the destination binding and database lifecycle with a PostgreSQL operator."
		}
	}
	return step
}

func backupDeliveryInspection(code string) string {
	switch code {
	case "destination_unavailable", "delivery_failed":
		return "Inspect the scheduled destination bucket and its backup delivery access."
	case "archive_exceeds_bucket_upload_limit":
		return "Check the destination bucket's upload limit against the archive size."
	case "export_unavailable", "export_expired", "export_failed", "run_deadline_exceeded":
		return "Inspect the scheduled export and its recorded failure."
	case "source_unavailable":
		return "Check availability of the source database for the scheduled backup."
	default:
		return "Inspect the recorded backup delivery failure."
	}
}
