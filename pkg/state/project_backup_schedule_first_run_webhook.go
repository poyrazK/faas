package state

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectBackupScheduleFirstRunWebhookTarget struct {
	AppID          string
	WebhookID      string
	ReceiverSHA256 [32]byte
}

type ProjectBackupScheduleFirstRunWebhookStore interface {
	RelayProjectBackupScheduleFirstRunWebhook(context.Context, time.Time) error
	RelayProjectBackupScheduleFirstRunOverdueWebhook(context.Context, time.Time) error
	RelayProjectBackupScheduleRecoveryWebhook(context.Context, time.Time) error
}

type ProjectBackupScheduleFirstRunWebhookDeliveryGuard interface {
	ProjectBackupScheduleFirstRunWebhookDeliveryAllowed(context.Context, AppWebhookDelivery, AppWebhook) (bool, error)
}

func QueueProjectBackupScheduleFirstRunWebhook(ctx context.Context, tx pgx.Tx, organizationID string,
	receipt api.ProjectBackupScheduleChangeReceipt, target ProjectBackupScheduleFirstRunWebhookTarget) error {
	appID, webhookID := mustPgUUID(target.AppID), mustPgUUID(target.WebhookID)
	q := sqlc.New()
	if _, err := q.GetProjectBackupScheduleFirstRunWebhookReceiver(ctx, tx, sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverParams{
		AppID: appID, WebhookID: webhookID, ProjectID: mustPgUUID(receipt.ProjectID), OrganizationID: mustPgUUID(organizationID),
		ReceiverSha256: target.ReceiverSHA256[:], EventType: api.PostgresBackupFirstRunWebhookEvent,
	}); err != nil {
		return mapErr(err)
	}
	return q.QueueProjectBackupScheduleFirstRunWebhook(ctx, tx, sqlc.QueueProjectBackupScheduleFirstRunWebhookParams{
		PlanID: mustPgUUID(receipt.PlanID), AppID: appID, WebhookID: webhookID, ReceiverSha256: target.ReceiverSHA256[:],
	})
}

func (s *PgStore) RelayProjectBackupScheduleFirstRunWebhook(ctx context.Context, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		job, err := q.ClaimProjectBackupScheduleFirstRunWebhook(ctx, tx, pgtype.Timestamptz{Time: now, Valid: true})
		if err != nil {
			return mapErr(err)
		}
		receiver, err := q.GetProjectBackupScheduleFirstRunWebhookReceiver(ctx, tx, sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverParams{
			AppID: job.AppID, WebhookID: job.WebhookID, ProjectID: job.ProjectID, OrganizationID: job.OrganizationID,
			ReceiverSha256: job.ReceiverSha256, EventType: api.PostgresBackupFirstRunWebhookEvent,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return q.MarkProjectBackupScheduleFirstRunWebhookSkipped(ctx, tx, job.PlanID)
		}
		if err != nil {
			return err
		}
		run, err := readProjectBackupScheduleFirstRun(ctx, tx, job.OwnerID, job.OrganizationID.String(), job.ProjectID.String(), job.PlanID.String())
		if err != nil {
			return err
		}
		payload, err := firstRunWebhookPayload(run, receiver.ProjectSlug, receiver.OrganizationSlug)
		if err != nil {
			return err
		}
		deliveryID, err := enqueuePinnedProjectWebhookDelivery(ctx, tx, receiver, job.AppID, job.WebhookID, AppWebhookEventPostgresBackupFirstRun, payload, now)
		switch {
		case errors.Is(err, ErrNotFound):
			return q.MarkProjectBackupScheduleFirstRunWebhookSkipped(ctx, tx, job.PlanID)
		case errors.Is(err, ErrQuotaExceeded):
			return q.RescheduleProjectBackupScheduleFirstRunWebhook(ctx, tx, sqlc.RescheduleProjectBackupScheduleFirstRunWebhookParams{
				PlanID: job.PlanID, AvailableAt: pgtype.Timestamptz{Time: now.Add(time.Minute), Valid: true},
			})
		case err != nil:
			return err
		}
		return q.RecordProjectBackupScheduleFirstRunWebhookDelivery(ctx, tx, sqlc.RecordProjectBackupScheduleFirstRunWebhookDeliveryParams{
			PlanID: job.PlanID, DeliveryID: deliveryID,
		})
	})
}

func enqueuePinnedProjectWebhookDelivery(ctx context.Context, tx pgx.Tx, receiver sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverRow,
	appID, webhookID pgtype.UUID, event AppWebhookEvent, payload []byte, now time.Time) (pgtype.UUID, error) {
	limits, ok := api.LimitsFor(api.Plan(receiver.AccountPlan))
	if !ok || limits.WebhookPerApp == 0 {
		return pgtype.UUID{}, ErrNotFound
	}
	delivery := AppWebhookDelivery{
		WebhookID: webhookID.String(), AppID: appID.String(), AccountID: receiver.AccountID.String(),
		Event: event, Payload: payload, Status: AppWebhookDeliveryPending, NextAttemptAt: now,
		AdmissionMaxPending: limits.WebhookOutboxMaxPending, AdmissionMaxBacklogBytes: int64(limits.WebhookOutboxMaxBacklogBytes),
	}
	if err := checkAppWebhookOutboxAdmissionTx(ctx, tx, delivery); err != nil {
		return pgtype.UUID{}, err
	}
	recorded, err := insertAppWebhookDelivery(ctx, tx, delivery)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return mustPgUUID(recorded.ID), nil
}

func firstRunWebhookPayload(run api.ProjectBackupScheduleFirstRun, project, organization string) ([]byte, error) {
	if !run.Done() {
		return nil, ErrConflict
	}
	return json.Marshal(api.PostgresBackupFirstRunWebhookPayload{
		EventID: run.PlanID, PlanID: run.PlanID, ProjectID: run.ProjectID, DatabaseID: run.DatabaseID,
		HeadroomGate: run.GateOutcome(), Status: run.Status, ErrorCode: run.ErrorCode, CompletedAt: run.CompletedAt,
		CheckPath: firstRunWebhookCheckPath(run, project, organization),
	})
}

func firstRunWebhookCheckPath(run api.ProjectBackupScheduleFirstRun, project, organization string) string {
	path := "/v1/projects/" + url.PathEscape(project)
	if organization != "" {
		path = "/v1/orgs/" + url.PathEscape(organization) + "/projects/" + url.PathEscape(project)
	}
	return path + "/backup-schedule-changes/" + run.PlanID + "/first-run?database=" + url.QueryEscape(run.DatabaseID)
}

func (s *PgStore) ProjectBackupScheduleFirstRunWebhookDeliveryAllowed(ctx context.Context, delivery AppWebhookDelivery, hook AppWebhook) (bool, error) {
	q := sqlc.New()
	id := mustPgUUID(delivery.ID)
	var binding sqlc.GetProjectBackupScheduleFirstRunWebhookBindingRow
	var err error
	switch delivery.Event {
	case AppWebhookEventPostgresBackupFirstRun:
		binding, err = q.GetProjectBackupScheduleFirstRunWebhookBinding(ctx, s.pool, id)
	case AppWebhookEventPostgresBackupFirstRunOverdue:
		row, readErr := q.GetProjectBackupScheduleFirstRunOverdueWebhookBinding(ctx, s.pool, id)
		binding, err = sqlc.GetProjectBackupScheduleFirstRunWebhookBindingRow(row), readErr
	case AppWebhookEventPostgresBackupScheduleRecovery:
		row, readErr := q.GetProjectBackupScheduleRecoveryWebhookBinding(ctx, s.pool, id)
		binding, err = sqlc.GetProjectBackupScheduleFirstRunWebhookBindingRow(row), readErr
	default:
		return false, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	targetHash := sha256.Sum256([]byte(hook.TargetURL))
	if binding.AppID.String() != delivery.AppID || binding.WebhookID.String() != delivery.WebhookID ||
		hook.AccountID != delivery.AccountID || !bytes.Equal(binding.ReceiverSha256, targetHash[:]) {
		return false, nil
	}
	receiver, err := q.GetProjectBackupScheduleFirstRunWebhookReceiver(ctx, s.pool, sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverParams{
		AppID: binding.AppID, WebhookID: binding.WebhookID, ProjectID: binding.ProjectID, OrganizationID: binding.OrganizationID,
		ReceiverSha256: binding.ReceiverSha256, EventType: string(delivery.Event),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil && receiver.AccountID.String() == delivery.AccountID, err
}
