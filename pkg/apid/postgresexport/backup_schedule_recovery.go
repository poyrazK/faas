package postgresexport

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrBackupScheduleRecoveryAlreadyStarted = errors.New("a recovery attempt has already been admitted for this backup schedule plan")
var ErrBackupScheduleRecoveryWebhookChanged = errors.New("the recovery webhook differs from the admitted receiver")
var ErrBackupScheduleRecoveryWebhookUnavailable = errors.New("the selected recovery webhook is no longer available")

type BackupScheduleRecoveryTarget struct {
	ProjectOwner, Organization, ProjectID, PlanID string
	DatabaseOwner, DatabaseID                     string
	Webhook                                       *api.BackupScheduleFirstRunWebhookRef
	Receiver                                      state.ProjectBackupScheduleFirstRunWebhookTarget
}

// StartScheduleRecovery admits and links the refresh in the same transaction.
// The reviewed plan lock serializes competing operation IDs and replays.
func (s *BackupSchedules) StartScheduleRecovery(ctx context.Context, target BackupScheduleRecoveryTarget, operation, digest string) error {
	return pgx.BeginFunc(ctx, s.store, func(tx pgx.Tx) error {
		q := sqlc.New()
		planID, database := scheduleUUID(target.PlanID), scheduleUUID(target.DatabaseID)
		project := scheduleUUID(target.ProjectID)
		review, err := q.LockProjectBackupScheduleRecovery(ctx, tx, sqlc.LockProjectBackupScheduleRecoveryParams{
			PlanID: planID, OwnerID: target.ProjectOwner, OrgID: target.Organization, ProjectID: project, DatabaseID: database,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBackupRefreshPlanChanged
		}
		if err != nil {
			return err
		}
		linked, err := q.ReadProjectBackupScheduleRecoveries(ctx, tx, sqlc.ReadProjectBackupScheduleRecoveriesParams{
			OwnerID: target.ProjectOwner, OrgID: target.Organization, ProjectID: project, PlanIds: []pgtype.UUID{planID},
		})
		if err != nil {
			return err
		}
		if len(linked) != 0 {
			receipt := linked[0]
			row := receipt.NativePostgresBackupRefresh
			if row.ID.String() != operation {
				return ErrBackupScheduleRecoveryAlreadyStarted
			}
			if target.Webhook != nil && (target.Webhook.WebhookID != receipt.WebhookID || target.Webhook.App != receipt.WebhookAppSlug) {
				return ErrBackupScheduleRecoveryWebhookChanged
			}
			return matchRefreshDigest(row, nil, digest)
		}
		firstRun := api.ProjectBackupScheduleFirstRun{Status: review.State, ErrorCode: review.ErrorCode}
		if !firstRun.RetryableDeliveryFailure() {
			return ErrBackupRefreshPlanChanged
		}
		if err := startRefreshTx(ctx, tx, target.DatabaseOwner, target.Organization, target.DatabaseID, operation, digest, pgtype.UUID{}, review.ConfigurationID.String()); err != nil {
			return err
		}
		if err := q.InsertProjectBackupScheduleRecovery(ctx, tx, sqlc.InsertProjectBackupScheduleRecoveryParams{
			PlanID: planID, DatabaseID: database, OperationID: scheduleUUID(operation),
		}); err != nil {
			return err
		}
		if target.Webhook == nil {
			return nil
		}
		if target.Receiver.AppID == "" || target.Receiver.WebhookID != target.Webhook.WebhookID {
			return ErrBackupScheduleRecoveryWebhookUnavailable
		}
		err = state.QueueProjectBackupScheduleRecoveryWebhook(ctx, tx, target.Organization, target.ProjectID, target.PlanID, target.Webhook.App, target.Receiver)
		if errors.Is(err, state.ErrNotFound) {
			return ErrBackupScheduleRecoveryWebhookUnavailable
		}
		return err
	})
}
