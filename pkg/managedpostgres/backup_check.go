package managedpostgres

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type backupCheckStore interface {
	readBackupCheckEvidence(ctx context.Context, accountID, databaseID string) (recordedRecoveryBackup, error)
}

// CheckBackup evaluates the archive captured for the latest delivery using only
// catalog evidence. Passing requires a completed verification of that delivery.
func (s *Service) CheckBackup(ctx context.Context, accountID, databaseID string, maxAge time.Duration) (api.ManagedPostgresBackupCheck, error) {
	id := databaseNullableUUID(databaseID)
	if !id.Valid || accountID == "" || maxAge <= 0 {
		return api.ManagedPostgresBackupCheck{}, ErrInvalid
	}
	store, ok := s.store.(backupCheckStore)
	if !ok {
		return api.ManagedPostgresBackupCheck{}, ErrUnsupported
	}
	readCtx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	databaseID = id.String()
	evidence, err := store.readBackupCheckEvidence(readCtx, accountID, databaseID)
	if err != nil {
		return api.ManagedPostgresBackupCheck{}, err
	}
	return assessBackupCheck(databaseID, evidence, s.now().UTC(), maxAge), nil
}

func assessBackupCheck(databaseID string, evidence recordedRecoveryBackup, at time.Time, maxAge time.Duration) api.ManagedPostgresBackupCheck {
	status := BackupVerificationStatus(databaseID, evidence.latest, evidence.passed, evidence.deliveryVerdict, evidence.delivery, evidence.digest)
	out := api.ManagedPostgresBackupCheck{
		DatabaseID: databaseID, EvaluatedAt: at, MaxAgeSeconds: maxAge.Seconds(),
		LatestArchiveID: status.LatestArchiveID, LastDeliveredAt: status.LastDeliveredAt, LatestRun: status.LatestRun, LastPassed: status.LastPassed,
	}
	out.Status, out.Code, out.Detail = backupCheckVerdict(&out, evidence, status, at, maxAge)
	out.Passed = out.Status == "passed"
	return out
}

func backupCheckVerdict(out *api.ManagedPostgresBackupCheck, evidence recordedRecoveryBackup, status api.ManagedPostgresBackupVerificationStatus, at time.Time, maxAge time.Duration) (string, string, string) {
	if out.LastDeliveredAt == nil {
		return "missing", "backup_delivery_missing", "No portable backup delivery is recorded for the current schedule."
	}
	if backupRunMatchesDelivery(evidence.latest, evidence.delivery, "") {
		switch evidence.latest.State {
		case "failed":
			return "failed", "backup_verification_failed", "Verification failed for the latest delivery."
		case "cleaning_up":
			return "cleanup_pending", "backup_verification_cleanup_pending", "Verification is waiting for temporary database cleanup."
		case "queued", "restoring", "checking":
			return "pending", "backup_verification_pending", "Verification is in progress for the latest delivery."
		}
	}
	if backupDeliveryFailure(evidence.latest, evidence.deliveryVerdict, evidence.delivery).ID.Valid {
		return "failed", "backup_verification_failed", "Verification failed for the latest delivery."
	}
	if !status.DeliveryVerifiable {
		return "unavailable", "backup_delivery_unverifiable", "The latest delivery has no recorded manifest checksum."
	}
	if !status.VerifiedLatest {
		if status.VerificationPending {
			return "pending", "backup_verification_pending", "The latest delivery is queued for automatic verification."
		}
		return "unverified", "backup_verification_missing", "The latest delivery has no passing verification."
	}
	run := status.LastPassed
	// VerifiedLatest is produced only by a matching passing receipt.
	age, ok := run.VerifiedCaptureAge(at)
	if !ok {
		return "unavailable", "backup_capture_evidence_unavailable", "The passing receipt has incomplete or inconsistent capture, check, or cleanup timestamps."
	}
	out.CapturedAt, out.CheckedAt = run.CapturedAt, run.CheckedAt
	seconds := age.Seconds()
	out.ArchiveAgeSeconds = &seconds
	if age > maxAge {
		return "stale", "backup_archive_stale", "The latest verified archive was captured outside the allowed age."
	}
	return "passed", "backup_archive_fresh", "The latest delivered archive passed verification and was captured within the allowed age."
}
