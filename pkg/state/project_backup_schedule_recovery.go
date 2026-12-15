package state

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectBackupScheduleRecoveryReader interface {
	ProjectBackupScheduleRecovery(context.Context, string, string, string, string) (api.BackupScheduleRecoveryReceipt, error)
}

func (s *PgStore) ProjectBackupScheduleRecovery(ctx context.Context, owner, org, project, plan string) (api.BackupScheduleRecoveryReceipt, error) {
	rows, err := readProjectBackupScheduleRecoveries(ctx, s.pool, owner, org, project, []pgtype.UUID{mustPgUUID(plan)})
	if err != nil {
		return api.BackupScheduleRecoveryReceipt{}, err
	}
	if len(rows) == 0 {
		return api.BackupScheduleRecoveryReceipt{Status: api.BackupScheduleRecoveryNotStarted}, nil
	}
	return projectBackupScheduleRecoveryWithWebhook(rows[0]), nil
}

func projectBackupScheduleRecoveryWithWebhook(row sqlc.ReadProjectBackupScheduleRecoveriesRow) api.BackupScheduleRecoveryReceipt {
	receipt := projectBackupScheduleRecoveryReceipt(row.NativePostgresBackupRefresh)
	if row.WebhookID == "" {
		return receipt
	}
	delivery := api.BackupScheduleFirstRunWebhookDelivery{
		AppID: row.WebhookAppID, WebhookID: row.WebhookID, DeliveryID: row.WebhookDeliveryID,
		Status: api.BackupScheduleFirstRunWebhookDeliveryStatus(row.WebhookDeliveryStatus), Attempt: int(row.WebhookAttempt),
	}
	if row.WebhookDeliveredAt.Valid {
		delivery.DeliveredAt = &row.WebhookDeliveredAt.Time
	}
	ready := receipt.Status == api.BackupScheduleRecoveryVerified || receipt.Status == api.BackupScheduleRecoveryFailed
	receipt.WebhookDelivery = firstRunWebhookDeliveryStatus(delivery, row.WebhookSkipped, ready)
	return receipt
}

func readProjectBackupScheduleRecoveries(ctx context.Context, db sqlc.DBTX, owner, org, project string, plans []pgtype.UUID) ([]sqlc.ReadProjectBackupScheduleRecoveriesRow, error) {
	return sqlc.New().ReadProjectBackupScheduleRecoveries(ctx, db, sqlc.ReadProjectBackupScheduleRecoveriesParams{
		OwnerID: owner, OrgID: org, ProjectID: mustPgUUID(project), PlanIds: plans,
	})
}

func projectBackupScheduleRecoveryReceipt(row sqlc.NativePostgresBackupRefresh) api.BackupScheduleRecoveryReceipt {
	result := api.BackupScheduleRecoveryReceipt{
		Status: api.BackupScheduleRecoveryInProgress, OperationID: row.ID.String(),
		RefreshState: row.State, StartedAt: &row.CreatedAt.Time, ErrorCode: row.ErrorCode,
	}
	if row.FinishedAt.Valid {
		result.FinishedAt = &row.FinishedAt.Time
	}
	if row.DeliveredAt.Valid {
		result.ArchiveID = row.ArchiveID.String()
	}
	switch row.State {
	case "passed":
		result.Status, result.VerificationRunID = api.BackupScheduleRecoveryVerified, row.VerificationID.String()
	case "failed":
		result.Status = api.BackupScheduleRecoveryFailed
	case "verifying":
		result.VerificationRunID = row.VerificationID.String()
	}
	return result
}
