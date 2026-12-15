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

func QueueProjectBackupScheduleFirstRunOverdueWebhook(ctx context.Context, tx pgx.Tx, organizationID string,
	receipt api.ProjectBackupScheduleChangeReceipt, plan api.ProjectBackupScheduleChangePlan, target ProjectBackupScheduleFirstRunWebhookTarget) error {
	var run api.ProjectBackupScheduleFirstRun
	populateProjectBackupScheduleFirstRun(&run, plan, nil)
	deadline, _ := run.ReviewedDeadline()
	if deadline.IsZero() {
		return api.ErrValidation("an overdue first-run webhook requires reviewed freshness deadlines")
	}
	appID, webhookID := mustPgUUID(target.AppID), mustPgUUID(target.WebhookID)
	q := sqlc.New()
	if _, err := q.GetProjectBackupScheduleFirstRunWebhookReceiver(ctx, tx, sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverParams{
		AppID: appID, WebhookID: webhookID, ProjectID: mustPgUUID(receipt.ProjectID), OrganizationID: mustPgUUID(organizationID),
		ReceiverSha256: target.ReceiverSHA256[:], EventType: api.PostgresBackupFirstRunOverdueWebhookEvent,
	}); err != nil {
		return mapErr(err)
	}
	return q.QueueProjectBackupScheduleFirstRunOverdueWebhook(ctx, tx, sqlc.QueueProjectBackupScheduleFirstRunOverdueWebhookParams{
		PlanID: mustPgUUID(receipt.PlanID), AppID: appID, WebhookID: webhookID,
		ReceiverSha256: target.ReceiverSHA256[:], AvailableAt: firstOverdueWebhookAttemptAt(deadline, run.MinimumHeadroomSeconds),
	})
}

func firstOverdueWebhookAttemptAt(deadline time.Time, margin int64) pgtype.Timestamptz {
	// PostgreSQL stores timestamps at microsecond precision. Positive headroom
	// still passes at the exact deadline.
	available := deadline.Truncate(time.Microsecond)
	if margin > 0 || !available.Equal(deadline) {
		available = available.Add(time.Microsecond)
	}
	return pgtype.Timestamptz{Time: available, Valid: true}
}

func (s *PgStore) RelayProjectBackupScheduleFirstRunOverdueWebhook(ctx context.Context, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		job, err := q.ClaimProjectBackupScheduleFirstRunOverdueWebhook(ctx, tx, pgtype.Timestamptz{Time: now, Valid: true})
		if err != nil {
			return mapErr(err)
		}
		if !job.RevisionActive {
			return q.MarkProjectBackupScheduleFirstRunOverdueWebhookSkipped(ctx, tx, job.PlanID)
		}
		run, err := readProjectBackupScheduleFirstRun(ctx, tx, job.OwnerID, job.OrganizationID.String(), job.ProjectID.String(), job.PlanID.String())
		if err != nil {
			return err
		}
		deadline, limitingID := run.ReviewedDeadline()
		if run.Done() || deadline.IsZero() {
			return q.MarkProjectBackupScheduleFirstRunOverdueWebhookSkipped(ctx, tx, job.PlanID)
		}
		if !run.IsOverdueAt(deadline, now) {
			return q.RescheduleProjectBackupScheduleFirstRunOverdueWebhook(ctx, tx, sqlc.RescheduleProjectBackupScheduleFirstRunOverdueWebhookParams{
				PlanID: job.PlanID, AvailableAt: firstOverdueWebhookAttemptAt(deadline, run.MinimumHeadroomSeconds),
			})
		}
		receiver, err := q.GetProjectBackupScheduleFirstRunWebhookReceiver(ctx, tx, sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverParams{
			AppID: job.AppID, WebhookID: job.WebhookID, ProjectID: job.ProjectID, OrganizationID: job.OrganizationID,
			ReceiverSha256: job.ReceiverSha256, EventType: api.PostgresBackupFirstRunOverdueWebhookEvent,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return q.MarkProjectBackupScheduleFirstRunOverdueWebhookSkipped(ctx, tx, job.PlanID)
		}
		if err != nil {
			return err
		}
		eventID := uuid.NewSHA1(uuid.UUID(job.PlanID.Bytes), []byte(api.PostgresBackupFirstRunOverdueWebhookEvent))
		payload, err := json.Marshal(api.PostgresBackupFirstRunOverdueWebhookPayload{
			EventID: eventID.String(), PlanID: run.PlanID, ProjectID: run.ProjectID, DatabaseID: run.DatabaseID,
			HeadroomGate: run.GateOutcome(), Status: run.Status, IssueCode: api.BackupScheduleIssueFirstRunOverdue,
			DeadlineAt: deadline, ObservedAt: now.UTC(), LimitingEnvironmentID: limitingID,
			CheckPath: firstRunWebhookCheckPath(run, receiver.ProjectSlug, receiver.OrganizationSlug),
		})
		if err != nil {
			return err
		}
		deliveryID, err := enqueuePinnedProjectWebhookDelivery(ctx, tx, receiver, job.AppID, job.WebhookID, AppWebhookEventPostgresBackupFirstRunOverdue, payload, now)
		switch {
		case errors.Is(err, ErrNotFound):
			return q.MarkProjectBackupScheduleFirstRunOverdueWebhookSkipped(ctx, tx, job.PlanID)
		case errors.Is(err, ErrQuotaExceeded):
			return q.RescheduleProjectBackupScheduleFirstRunOverdueWebhook(ctx, tx, sqlc.RescheduleProjectBackupScheduleFirstRunOverdueWebhookParams{
				PlanID: job.PlanID, AvailableAt: pgtype.Timestamptz{Time: now.Add(time.Minute), Valid: true},
			})
		case err != nil:
			return err
		}
		return q.RecordProjectBackupScheduleFirstRunOverdueWebhookDelivery(ctx, tx, sqlc.RecordProjectBackupScheduleFirstRunOverdueWebhookDeliveryParams{
			PlanID: job.PlanID, DeliveryID: deliveryID,
		})
	})
}
