package managedpostgres

import (
	"time"
)

const (
	backupAlertFailed  = "backup_failed"
	backupAlertOverdue = "backup_overdue"
	backupAlertCleanup = "backup_cleanup_stalled"
)

func backupRecoveryAlertConditions(database string, b recordedRecoveryBackup, grace time.Duration, now time.Time) []recoveryAlertChange {
	status := BackupVerificationStatus(database, b.latest, b.passed, b.deliveryVerdict, b.delivery, b.digest)
	currentRun := backupRunMatchesDelivery(b.latest, b.delivery, "")
	hasDelivery := status.LastDeliveredAt != nil && databaseNullableUUID(status.LatestArchiveID).Valid
	failed := backupDeliveryFailure(b.latest, b.deliveryVerdict, b.delivery)
	cleanupStalled := b.latest.State == "cleaning_up" && b.latest.CleanupStartedAt.Valid &&
		now.Sub(b.latest.CleanupStartedAt.Time) >= grace && databaseNullableUUID(BackupArchiveID(b.latest.ArchiveKey)).Valid

	failure := recoveryAlertChange{condition: backupAlertFailed}
	switch {
	case status.VerifiedLatest:
		failure.resolution = "verified"
	case !hasDelivery:
		failure.resolution = "condition_cleared"
	case failed.ID.Valid:
		failure = newBackupAlert(backupAlertFailed, "backup_verification_failed", status.LatestArchiveID, failed.ID.String())
	}

	overdue := recoveryAlertChange{condition: backupAlertOverdue, resolution: "condition_cleared"}
	switch {
	case status.VerifiedLatest:
		overdue.resolution = "verified"
	case hasDelivery && !failed.ID.Valid && !cleanupStalled && now.Sub(*status.LastDeliveredAt) >= grace:
		var runID string
		if currentRun {
			runID = b.latest.ID.String()
		}
		overdue = newBackupAlert(backupAlertOverdue, "backup_verification_overdue", status.LatestArchiveID, runID)
	}

	cleanup := recoveryAlertChange{condition: backupAlertCleanup, resolution: "condition_cleared"}
	if cleanupStalled {
		cleanup = newBackupAlert(backupAlertCleanup, "backup_verification_cleanup_stalled", BackupArchiveID(b.latest.ArchiveKey), b.latest.ID.String())
	}

	changes := []recoveryAlertChange{failure, overdue, cleanup}
	if status.LastPassed != nil && status.LastPassed.CheckedAt != nil {
		for i := range changes {
			changes[i].lastBackupPass = *status.LastPassed.CheckedAt
		}
	}
	return changes
}

func newBackupAlert(condition, code, archiveID, runID string) recoveryAlertChange {
	change := recoveryAlertChange{condition: condition, code: code, archiveID: archiveID, runID: runID, nextAction: "inspect_portable_backup"}
	if runID != "" {
		change.nextAction = "inspect_backup_verification_run"
	}
	return change
}
