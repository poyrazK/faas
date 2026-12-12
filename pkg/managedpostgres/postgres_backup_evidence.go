package managedpostgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func BackupArchiveID(key string) string {
	return strings.TrimSuffix(path.Base(key), ".dump")
}

func backupTimestamp(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	at := t.Time.UTC()
	return &at
}

func BackupVerificationReceipt(run sqlc.NativePostgresBackupVerification) api.ManagedPostgresBackupVerification {
	return api.ManagedPostgresBackupVerification{
		RunID: run.ID.String(), DatabaseID: run.DatabaseID.String(), ArchiveID: BackupArchiveID(run.ArchiveKey),
		State: run.State, ErrorCode: run.ErrorCode, CleanupCode: run.CleanupCode,
		DeliveredAt: run.DeliveredAt.Time.UTC(), CreatedAt: run.CreatedAt.Time.UTC(),
		CapturedAt: backupTimestamp(run.CapturedAt), CheckedAt: backupTimestamp(run.CheckedAt), FinishedAt: backupTimestamp(run.FinishedAt),
	}
}

func backupRunMatchesDelivery(run sqlc.NativePostgresBackupVerification, delivery sqlc.NativePostgresBackupSchedule, digest string) bool {
	return run.ID.Valid && delivery.LastSuccessAt.Valid && run.ArchiveKey == delivery.LastArchiveKey.String &&
		run.DeliveredAt.Time.Equal(delivery.LastSuccessAt.Time) && run.BucketID == delivery.BucketID &&
		run.BucketAccountID == delivery.BucketAccountID && run.BucketAppID == delivery.BucketAppID &&
		(digest == "" || run.ManifestSha256 == digest)
}

// backupDeliveryFailure keeps the most recent completed verdict in force
// while another verification of that delivery runs.
func backupDeliveryFailure(latest, deliveryVerdict sqlc.NativePostgresBackupVerification, delivery sqlc.NativePostgresBackupSchedule) sqlc.NativePostgresBackupVerification {
	if !deliveryVerdict.ID.Valid {
		deliveryVerdict = latest
	}
	if deliveryVerdict.State == "failed" && backupRunMatchesDelivery(deliveryVerdict, delivery, "") {
		return deliveryVerdict
	}
	return sqlc.NativePostgresBackupVerification{}
}

// BackupVerificationStatus projects the same recorded evidence for manual
// status reads and the recovery report. It does not contact Object Storage.
func BackupVerificationStatus(database string, latest, passed, deliveryVerdict sqlc.NativePostgresBackupVerification, delivery sqlc.NativePostgresBackupSchedule, digest string) api.ManagedPostgresBackupVerificationStatus {
	out := api.ManagedPostgresBackupVerificationStatus{
		DatabaseID: database, LastDeliveredAt: backupTimestamp(delivery.LastSuccessAt), DeliveryVerifiable: digest != "",
		VerifyAfterDelivery: delivery.VerificationPolicySubject != "", VerificationPending: delivery.VerificationPending,
	}
	if delivery.LastArchiveKey.Valid {
		out.LatestArchiveID = BackupArchiveID(delivery.LastArchiveKey.String)
	}
	if latest.ID.Valid {
		receipt := BackupVerificationReceipt(latest)
		out.LatestRun = &receipt
		if out.VerificationPending && !receipt.Done() {
			out.VerificationBlocker = "previous_verification_active"
		}
	}
	if deliveryVerdict.State == "passed" && backupRunMatchesDelivery(deliveryVerdict, delivery, digest) {
		passed = deliveryVerdict
	}
	if passed.ID.Valid {
		receipt := BackupVerificationReceipt(passed)
		out.LastPassed = &receipt
	}
	failedCurrentDelivery := backupDeliveryFailure(latest, deliveryVerdict, delivery).ID.Valid
	out.VerifiedLatest = !failedCurrentDelivery && backupRunMatchesDelivery(passed, delivery, digest)
	return out
}

// BackupDeliveryManifestDigest checks the current schedule's delivery receipt
// or hashes the authenticated export manifest retained for a legacy delivery.
func BackupDeliveryManifestDigest(delivery sqlc.NativePostgresBackupSchedule, manifest *api.ManagedPostgresExportManifest) (string, error) {
	if delivery.LastManifestArchiveKey.Valid && delivery.LastManifestArchiveKey.String == delivery.LastArchiveKey.String && delivery.LastManifestSha256.Valid {
		return delivery.LastManifestSha256.String, nil
	}
	if manifest == nil {
		return "", nil
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:]), nil
}

type recordedRecoveryBackup struct {
	delivery        sqlc.NativePostgresBackupSchedule
	digest          string
	latest          sqlc.NativePostgresBackupVerification
	passed          sqlc.NativePostgresBackupVerification
	deliveryVerdict sqlc.NativePostgresBackupVerification
}

func readRecoveryBackupRecords(ctx context.Context, tx sqlc.DBTX, ids []pgtype.UUID) (map[string]recordedRecoveryBackup, error) {
	q := sqlc.New()
	deliveries, err := q.ReadNativePostgresRecoveryBackupDeliveries(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	runs, err := q.ReadNativePostgresRecoveryBackupRuns(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	recorded := make(map[string]recordedRecoveryBackup, len(deliveries))
	for _, row := range deliveries {
		var legacy *api.ManagedPostgresExportManifest
		if err := json.Unmarshal(row.LegacyManifest, &legacy); err != nil {
			return nil, err
		}
		digest, err := BackupDeliveryManifestDigest(row.NativePostgresBackupSchedule, legacy)
		if err != nil {
			return nil, err
		}
		recorded[row.NativePostgresBackupSchedule.DatabaseID.String()] = recordedRecoveryBackup{delivery: row.NativePostgresBackupSchedule, digest: digest}
	}
	for _, row := range runs {
		run := row.NativePostgresBackupVerification
		id := run.DatabaseID.String()
		history := recorded[id]
		switch {
		case row.DeliveryVerdict:
			history.deliveryVerdict = run
		case row.PassedOnly:
			history.passed = run
		default:
			history.latest = run
		}
		recorded[id] = history
	}
	return recorded, nil
}

func readRecoveryBackupEvidence(ctx context.Context, tx sqlc.DBTX, ids []pgtype.UUID) (map[string]*api.ManagedPostgresRecoveryBackup, error) {
	recorded, err := readRecoveryBackupRecords(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*api.ManagedPostgresRecoveryBackup, len(recorded))
	for id, row := range recorded {
		out[id] = assessRecoveryBackup(id, row)
	}
	return out, nil
}

func assessRecoveryBackup(database string, evidence recordedRecoveryBackup) *api.ManagedPostgresRecoveryBackup {
	latest, delivery := evidence.latest, evidence.delivery
	status := BackupVerificationStatus(database, latest, evidence.passed, evidence.deliveryVerdict, delivery, evidence.digest)
	out := &api.ManagedPostgresRecoveryBackup{
		LastDeliveredAt: status.LastDeliveredAt, VerifiedLatest: status.VerifiedLatest, LatestArchiveID: status.LatestArchiveID,
		LatestRun: status.LatestRun, LastPassed: status.LastPassed, VerifyAfterDelivery: status.VerifyAfterDelivery,
		VerificationPending: status.VerificationPending, VerificationBlocker: status.VerificationBlocker,
	}
	current := backupRunMatchesDelivery(latest, delivery, "")
	failure := backupDeliveryFailure(latest, evidence.deliveryVerdict, delivery)
	switch {
	case latest.State == "cleaning_up":
		out.State = "cleanup_pending"
	case status.LastDeliveredAt == nil:
		out.State = "no_delivery"
	case current && status.LatestRun != nil && !status.LatestRun.Done():
		out.State = "verification_running"
	case failure.ID.Valid:
		out.State = "verification_failed"
		receipt := BackupVerificationReceipt(failure)
		out.FailedRun = &receipt
	case status.VerifiedLatest:
		out.State = "verified"
	case !status.DeliveryVerifiable:
		out.State = "delivery_unverifiable"
	default:
		out.State = "delivered_unverified"
	}
	return out
}
