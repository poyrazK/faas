package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectBackupScheduleFirstRunReader interface {
	ProjectBackupScheduleFirstRun(context.Context, string, string, string, string) (api.ProjectBackupScheduleFirstRun, error)
}

func StartProjectBackupScheduleFirstRunTracking(ctx context.Context, tx pgx.Tx, receipt api.ProjectBackupScheduleChangeReceipt, revision string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO native_postgres_reviewed_backup_first_runs (plan_id, database_id, configuration_id, scheduled_at)
		VALUES ($1,$2,$3,$4)
	`, receipt.PlanID, receipt.DatabaseID, revision, receipt.NextRunAt)
	if err != nil || !receipt.NotifyFirstRun {
		return err
	}
	id, err := parsePgUUID(receipt.PlanID)
	if err != nil {
		return err
	}
	return sqlc.New().QueueProjectBackupScheduleFirstRunNotification(ctx, tx, id)
}

func (s *PgStore) ProjectBackupScheduleFirstRun(ctx context.Context, owner, org, projectID, planID string) (api.ProjectBackupScheduleFirstRun, error) {
	return readProjectBackupScheduleFirstRun(ctx, s.pool, owner, org, projectID, planID)
}

func readProjectBackupScheduleFirstRun(ctx context.Context, db sqlc.DBTX, owner, org, projectID, planID string) (api.ProjectBackupScheduleFirstRun, error) {
	return scanProjectBackupScheduleFirstRun(db.QueryRow(ctx, projectBackupScheduleFirstRunSelect+`
		WHERE c.owner_id=$1 AND c.org_id=$2 AND c.project_id=$3 AND c.id=$4
	`, owner, org, projectID, planID, nil))
}

const projectBackupScheduleFirstRunSelect = `
		SELECT c.plan, (c.receipt->>'next_run_at')::timestamptz, c.environment_ids,
		       COALESCE(r.state, ''), COALESCE(r.configuration_id::text, ''), r.scheduled_at,
		       COALESCE(r.run_id::text, ''), r.started_at, r.delivered_at,
		       COALESCE(r.verification_id::text, ''), r.completed_at, COALESCE(r.error_code, ''),
		       COALESCE(n.email_status, ''), n.sent_at,
		       COALESCE(w.app_id::text, ''), COALESCE(w.webhook_id::text, ''), COALESCE(w.delivery_id::text, ''),
		       COALESCE(w.skipped, false), COALESCE(d.status, ''), COALESCE(d.attempt, 0), d.delivered_at,
		       COALESCE(ow.app_id::text, ''), COALESCE(ow.webhook_id::text, ''), COALESCE(ow.delivery_id::text, ''),
		       COALESCE(ow.skipped, false), COALESCE(od.status, ''), COALESCE(od.attempt, 0), od.delivered_at,
		       COALESCE(s.configuration_id = r.configuration_id, false),
		       observation.observed_at, (c.receipt->>'applied_at')::timestamptz,
		       CASE WHEN r.state IN ('scheduled', 'delivering') AND s.configuration_id = r.configuration_id
		                 AND s.next_run_at = r.scheduled_at AND s.run_id IS NOT DISTINCT FROM r.run_id AND NOT s.refresh_run
		                 AND isfinite(s.retry_at) AND s.retry_at > observation.observed_at AND (s.lease_until IS NULL OR s.lease_until <= observation.observed_at)
		            THEN s.retry_at END,
		       COALESCE(x.state, ''), x.created_at,
		       COALESCE(r.state = 'awaiting_verification' AND s.verification_pending AND
		                (s.last_scheduled_configuration_id, s.last_scheduled_at, s.last_archive_key) =
		                (r.configuration_id, r.scheduled_at, r.archive_key) AND s.last_archive_key = s.last_scheduled_archive_key, false),
		       COALESCE(r.state = 'awaiting_verification' AND EXISTS (
		            SELECT 1 FROM native_postgres_backup_verifications active
		            WHERE active.database_id = r.database_id AND active.org_id = c.org_id AND active.finished_at IS NULL
		       ), false),
		       COALESCE(v.state, ''), v.created_at, v.checked_at, v.cleanup_started_at,
		       CASE WHEN isfinite(v.retry_at) AND v.retry_at > observation.observed_at AND (v.lease_until IS NULL OR v.lease_until <= observation.observed_at)
		            THEN v.retry_at END
		FROM native_postgres_backup_schedule_changes c
		CROSS JOIN (SELECT coalesce($5::timestamptz, statement_timestamp()) AS observed_at) observation
		LEFT JOIN native_postgres_reviewed_backup_first_runs r ON r.plan_id=c.id
		LEFT JOIN native_postgres_reviewed_backup_notifications n ON n.plan_id=r.plan_id
		LEFT JOIN native_postgres_reviewed_backup_webhooks w ON w.plan_id=r.plan_id
		LEFT JOIN app_webhook_deliveries d ON d.id=w.delivery_id AND d.webhook_id=w.webhook_id AND d.app_id=w.app_id
		LEFT JOIN native_postgres_reviewed_backup_overdue_webhooks ow ON ow.plan_id=r.plan_id
		LEFT JOIN app_webhook_deliveries od ON od.id=ow.delivery_id AND od.webhook_id=ow.webhook_id AND od.app_id=ow.app_id
		LEFT JOIN native_postgres_backup_schedules s ON s.database_id=c.database_id AND s.org_id=c.org_id
		LEFT JOIN native_postgres_exports x ON r.state='delivering' AND x.id=r.run_id AND x.database_id=r.database_id
		    AND x.org_id=c.org_id
		    AND (x.expires_at > observation.observed_at
		         OR (x.state='ready' AND s.run_id=x.id AND s.owner_id=x.owner_id AND s.run_deadline > observation.observed_at))
		LEFT JOIN native_postgres_backup_verifications v ON r.state='verifying' AND v.id=r.verification_id
		    AND v.database_id=r.database_id AND v.org_id=c.org_id AND v.finished_at IS NULL
		    AND (v.schedule_configuration_id, v.scheduled_at, v.archive_key) = (r.configuration_id, r.scheduled_at, r.archive_key)
`

func scanProjectBackupScheduleFirstRun(row pgx.Row) (api.ProjectBackupScheduleFirstRun, error) {
	var plan api.ProjectBackupScheduleChangePlan
	var result api.ProjectBackupScheduleFirstRun
	var appliedRunAt *time.Time
	var notification api.BackupScheduleFirstRunNotification
	var webhook, overdueWebhook api.BackupScheduleFirstRunWebhookDelivery
	var webhookSkipped, overdueSkipped, revisionActive bool
	var pending reviewedBackupPendingEvidence
	err := row.Scan(
		&plan, &appliedRunAt, &result.ReviewedEnvironmentIDs, &result.Status, &result.ScheduleRevision, &result.ScheduledAt,
		&result.RunID, &result.StartedAt, &result.DeliveredAt, &result.VerificationRunID, &result.CompletedAt, &result.ErrorCode,
		&notification.Status, &notification.SentAt,
		&webhook.AppID, &webhook.WebhookID, &webhook.DeliveryID, &webhookSkipped, &webhook.Status, &webhook.Attempt, &webhook.DeliveredAt,
		&overdueWebhook.AppID, &overdueWebhook.WebhookID, &overdueWebhook.DeliveryID, &overdueSkipped,
		&overdueWebhook.Status, &overdueWebhook.Attempt, &overdueWebhook.DeliveredAt, &revisionActive,
		&pending.observedAt, &pending.appliedAt, &pending.scheduleRetryAt, &pending.exportState, &pending.exportCreatedAt,
		&pending.admissionPending, &pending.verificationActive, &pending.verificationState, &pending.verificationCreated,
		&pending.verificationChecked, &pending.cleanupStarted, &pending.verificationRetryAt,
	)
	if err != nil {
		return result, mapErr(err)
	}
	populateProjectBackupScheduleFirstRun(&result, plan, appliedRunAt)
	result.PendingDiagnostics = reviewedBackupPendingDiagnostics(result, pending)
	if notification.Status != "" {
		if notification.Status == api.BackupScheduleNotificationQueued && !result.Done() {
			notification.Status = api.BackupScheduleNotificationWaiting
		}
		result.Notification = &notification
	}
	if webhook.WebhookID != "" {
		result.WebhookDelivery = firstRunWebhookDeliveryStatus(webhook, webhookSkipped, result.Done())
	}
	if overdueWebhook.WebhookID != "" {
		deadline, _ := result.ReviewedDeadline()
		result.OverdueWebhookDelivery = firstRunWebhookDeliveryStatus(overdueWebhook,
			overdueSkipped || !revisionActive || result.Done() || deadline.IsZero(), result.IsOverdueAt(deadline, time.Now().UTC()))
	}
	return result, nil
}

func firstRunWebhookDeliveryStatus(delivery api.BackupScheduleFirstRunWebhookDelivery, skipped, ready bool) *api.BackupScheduleFirstRunWebhookDelivery {
	switch {
	case delivery.Status != "":
	case delivery.DeliveryID != "":
		delivery.Status = api.BackupScheduleWebhookUnavailable
	case skipped:
		delivery.Status = api.BackupScheduleWebhookSkipped
	case ready:
		delivery.Status = api.BackupScheduleWebhookQueued
	default:
		delivery.Status = api.BackupScheduleWebhookWaiting
	}
	return &delivery
}

func populateProjectBackupScheduleFirstRun(result *api.ProjectBackupScheduleFirstRun, plan api.ProjectBackupScheduleChangePlan, appliedRunAt *time.Time) {
	result.PlanID, result.Project, result.ProjectID = plan.ID, plan.Impact.Project, plan.Impact.ProjectID
	result.Database, result.DatabaseID = plan.Impact.DatabaseName, plan.Impact.DatabaseID
	result.MinimumHeadroomSeconds, result.Scope = plan.MinimumHeadroomSeconds, plan.Impact.Scope
	result.Environments = make([]api.ProjectBackupScheduleFirstRunEnvironment, 0, len(plan.Impact.Environments))
	for _, row := range plan.Impact.Environments {
		result.Environments = append(result.Environments, api.ProjectBackupScheduleFirstRunEnvironment{
			Environment: row.Environment, EnvironmentID: row.EnvironmentID, PolicyRevision: row.PolicyRevision,
			Workloads: row.Workloads, FreshUntil: row.FreshUntil, ProjectedHeadroomSeconds: row.CompletionSecondsBeforeExpiry,
		})
	}
	switch {
	case appliedRunAt == nil:
		result.Status = "not_applied"
	case !matchesReviewedBackupSlot(*result, *appliedRunAt):
		result.Status, result.ScheduledAt = "tracking_unavailable", appliedRunAt
	case result.Status == "verified":
		result.CompareVerifiedHeadroom()
	}
}

func matchesReviewedBackupSlot(run api.ProjectBackupScheduleFirstRun, appliedRunAt time.Time) bool {
	return run.ScheduleRevision != "" && run.ScheduledAt != nil && run.ScheduledAt.Equal(appliedRunAt)
}
