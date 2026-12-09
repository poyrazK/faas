package managedpostgres

import (
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type PromotionBackupCheck struct {
	Database          Database
	Check             api.ManagedPostgresBackupCheck
	DeliveryErrorCode string
}

type promotionBackupDestination struct {
	BucketAccountID pgtype.UUID `json:"bucket_account_id"`
	BucketAppID     pgtype.UUID `json:"bucket_app_id"`
	BucketID        pgtype.UUID `json:"bucket_id"`
}

type promotionBackupDelivery struct {
	promotionBackupDestination
	LastErrorCode          pgtype.Text        `json:"last_error_code"`
	LastSuccessAt          pgtype.Timestamptz `json:"last_success_at"`
	LastArchiveKey         pgtype.Text        `json:"last_archive_key"`
	LastManifestArchiveKey pgtype.Text        `json:"last_manifest_archive_key"`
	LastManifestSha256     pgtype.Text        `json:"last_manifest_sha256"`
	VerificationPending    bool               `json:"verification_pending"`
}

type promotionBackupRun struct {
	promotionBackupDestination
	PassedOnly      bool               `json:"passed_only"`
	DeliveryVerdict bool               `json:"delivery_verdict"`
	ID              pgtype.UUID        `json:"id"`
	DatabaseID      pgtype.UUID        `json:"database_id"`
	ArchiveKey      string             `json:"archive_key"`
	ManifestSha256  string             `json:"manifest_sha256"`
	DeliveredAt     pgtype.Timestamptz `json:"delivered_at"`
	CreatedAt       pgtype.Timestamptz `json:"created_at"`
	State           string             `json:"state"`
	ErrorCode       string             `json:"error_code"`
	CleanupCode     string             `json:"cleanup_code"`
	CapturedAt      pgtype.Timestamptz `json:"captured_at"`
	CheckedAt       pgtype.Timestamptz `json:"checked_at"`
	FinishedAt      pgtype.Timestamptz `json:"finished_at"`
}

func (r promotionBackupRun) row() sqlc.NativePostgresBackupVerification {
	return sqlc.NativePostgresBackupVerification{
		ID: r.ID, DatabaseID: r.DatabaseID, BucketAccountID: r.BucketAccountID, BucketAppID: r.BucketAppID, BucketID: r.BucketID,
		ArchiveKey: r.ArchiveKey, ManifestSha256: r.ManifestSha256, DeliveredAt: r.DeliveredAt, CreatedAt: r.CreatedAt,
		State: r.State, ErrorCode: r.ErrorCode, CleanupCode: r.CleanupCode, CapturedAt: r.CapturedAt, CheckedAt: r.CheckedAt, FinishedAt: r.FinishedAt,
	}
}

// AssessPromotionBackups applies the standalone backup verdict to a single
// catalog snapshot read by promotion admission.
func (s *Service) AssessPromotionBackups(data []byte, maxAge time.Duration) (map[string]PromotionBackupCheck, error) {
	var rows []struct {
		ID             string                             `json:"database_id"`
		AccountID      string                             `json:"account_id"`
		OrgID          string                             `json:"org_id"`
		State          State                              `json:"state"`
		Delivery       promotionBackupDelivery            `json:"delivery"`
		LegacyManifest *api.ManagedPostgresExportManifest `json:"legacy_manifest"`
		Runs           []promotionBackupRun               `json:"runs"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, err
	}
	at := s.now().UTC()
	out := make(map[string]PromotionBackupCheck, len(rows))
	for _, r := range rows {
		d := r.Delivery
		evidence := recordedRecoveryBackup{delivery: sqlc.NativePostgresBackupSchedule{
			BucketAccountID: d.BucketAccountID, BucketAppID: d.BucketAppID, BucketID: d.BucketID,
			LastSuccessAt: d.LastSuccessAt, LastArchiveKey: d.LastArchiveKey, LastManifestArchiveKey: d.LastManifestArchiveKey,
			LastManifestSha256: d.LastManifestSha256, VerificationPending: d.VerificationPending,
		}}
		digest, err := BackupDeliveryManifestDigest(evidence.delivery, r.LegacyManifest)
		if err != nil {
			return nil, err
		}
		evidence.digest = digest
		for _, run := range r.Runs {
			switch {
			case run.DeliveryVerdict:
				evidence.deliveryVerdict = run.row()
			case run.PassedOnly:
				evidence.passed = run.row()
			default:
				evidence.latest = run.row()
			}
		}
		check := assessBackupCheck(r.ID, evidence, at, maxAge)
		if r.State == StateDeleting || r.State == StateDeleted {
			check.Passed, check.Status, check.Code = false, "unavailable", "backup_database_retiring"
			check.Detail = "The destination database is being retired."
		}
		var deliveryErrorCode string
		if d.LastErrorCode.Valid && api.IsProjectBackupDeliveryFailureCode(d.LastErrorCode.String) {
			deliveryErrorCode = d.LastErrorCode.String
		}
		out[r.ID] = PromotionBackupCheck{
			Database:          Database{ID: r.ID, AccountID: r.AccountID, OrgID: r.OrgID, State: r.State},
			Check:             check,
			DeliveryErrorCode: deliveryErrorCode,
		}
	}
	return out, nil
}
