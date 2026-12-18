package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func QueueProjectBackupScheduleRecoveryWebhook(ctx context.Context, tx pgx.Tx, org, project, plan, appSlug string, target ProjectBackupScheduleFirstRunWebhookTarget) error {
	appID, webhookID := mustPgUUID(target.AppID), mustPgUUID(target.WebhookID)
	q := sqlc.New()
	if _, err := q.GetProjectBackupScheduleFirstRunWebhookReceiver(ctx, tx, sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverParams{
		AppID: appID, WebhookID: webhookID, ProjectID: mustPgUUID(project), OrganizationID: mustPgUUID(org),
		ReceiverSha256: target.ReceiverSHA256[:], EventType: api.PostgresBackupScheduleRecoveryWebhookEvent,
	}); err != nil {
		return mapErr(err)
	}
	return q.QueueProjectBackupScheduleRecoveryWebhook(ctx, tx, sqlc.QueueProjectBackupScheduleRecoveryWebhookParams{
		PlanID: mustPgUUID(plan), AppID: appID, AppSlug: appSlug, WebhookID: webhookID, ReceiverSha256: target.ReceiverSHA256[:],
	})
}

func (s *PgStore) RelayProjectBackupScheduleRecoveryWebhook(ctx context.Context, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		job, err := q.ClaimProjectBackupScheduleRecoveryWebhook(ctx, tx, pgtype.Timestamptz{Time: now, Valid: true})
		if err != nil {
			return mapErr(err)
		}
		receiver, err := q.GetProjectBackupScheduleFirstRunWebhookReceiver(ctx, tx, sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverParams{
			AppID: job.AppID, WebhookID: job.WebhookID, ProjectID: job.ProjectID, OrganizationID: job.OrganizationID,
			ReceiverSha256: job.ReceiverSha256, EventType: api.PostgresBackupScheduleRecoveryWebhookEvent,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return q.MarkProjectBackupScheduleRecoveryWebhookSkipped(ctx, tx, job.PlanID)
		}
		if err != nil {
			return err
		}
		receipt := projectBackupScheduleRecoveryReceipt(job.NativePostgresBackupRefresh)
		scope := api.ProjectBackupScheduleRecoveryScope{
			PlanID: job.PlanID.String(), Project: receiver.ProjectSlug,
			ProjectID: job.ProjectID.String(), DatabaseID: job.NativePostgresBackupRefresh.DatabaseID.String(),
		}
		payload, err := json.Marshal(api.PostgresBackupScheduleRecoveryWebhookPayload{
			EventID: uuid.NewSHA1(uuid.UUID(job.PlanID.Bytes), []byte(api.PostgresBackupScheduleRecoveryWebhookEvent)).String(),
			PlanID:  scope.PlanID, ProjectID: scope.ProjectID, DatabaseID: scope.DatabaseID,
			OperationID: receipt.OperationID, Status: receipt.Status, ErrorCode: receipt.ErrorCode, FinishedAt: *receipt.FinishedAt,
			StatusPath: scope.RecoveryStatusCheck(receiver.OrganizationSlug).APIPath,
		})
		if err != nil {
			return err
		}
		deliveryID, err := enqueuePinnedProjectWebhookDelivery(ctx, tx, receiver, job.AppID, job.WebhookID, AppWebhookEventPostgresBackupScheduleRecovery, payload, now)
		switch {
		case errors.Is(err, ErrNotFound):
			return q.MarkProjectBackupScheduleRecoveryWebhookSkipped(ctx, tx, job.PlanID)
		case errors.Is(err, ErrQuotaExceeded):
			return q.RescheduleProjectBackupScheduleRecoveryWebhook(ctx, tx, sqlc.RescheduleProjectBackupScheduleRecoveryWebhookParams{
				PlanID: job.PlanID, AvailableAt: pgtype.Timestamptz{Time: now.Add(time.Minute), Valid: true},
			})
		case err != nil:
			return err
		}
		return q.RecordProjectBackupScheduleRecoveryWebhookDelivery(ctx, tx, sqlc.RecordProjectBackupScheduleRecoveryWebhookDeliveryParams{
			PlanID: job.PlanID, DeliveryID: deliveryID,
		})
	})
}
