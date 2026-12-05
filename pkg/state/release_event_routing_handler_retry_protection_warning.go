package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ReleaseEventRoutingHandlerRetryProtectionWarningStore interface {
	ProcessNextReleaseEventRoutingHandlerRetryProtectionWarning(context.Context, time.Time) (bool, error)
}

func (s *PgStore) ProcessNextReleaseEventRoutingHandlerRetryProtectionWarning(ctx context.Context, now time.Time) (bool, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	warning, err := q.ClaimReleaseEventRoutingHandlerRetryProtectionWarning(ctx, tx, sqlc.ClaimReleaseEventRoutingHandlerRetryProtectionWarningParams{
		NowAt: pgtypeFromTime(now), WarningUntil: pgtypeFromTime(now.Add(api.EventRecoveryExpiryWarning)),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim routing handler retry protection warning: %w", err)
	}
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
		AccountID: warning.AccountID, AppID: warning.AppID, DeploymentID: warning.DeploymentID, IncidentID: warning.IncidentID,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("read routing handler retry protection warning scope: %w", err)
	}
	if err == nil && scope.PublisherOrgID == warning.PublisherOrgID {
		// Recheck the held items under row locks so the count reflects any
		// admission or cancellation committed before warning enqueue.
		count, err := q.CountReleaseEventRoutingHandlerRetryProtectedItems(ctx, tx, sqlc.CountReleaseEventRoutingHandlerRetryProtectedItemsParams{
			AccountID: warning.AccountID, SelectionID: warning.SelectionID,
		})
		if err != nil {
			return false, fmt.Errorf("recheck protected routing handler retry items: %w", err)
		}
		if count > 0 {
			if err := enqueueRoutingHandlerRetryProtectionWarning(ctx, q, tx, warning, int(count), now); err != nil {
				return false, fmt.Errorf("enqueue routing handler retry protection warning: %w", err)
			}
		}
	}
	if err := q.MarkReleaseEventRoutingHandlerRetryProtectionWarningProcessed(ctx, tx, warning.SelectionID); err != nil {
		return false, fmt.Errorf("mark routing handler retry protection warning processed: %w", err)
	}
	return true, tx.Commit(ctx)
}

func enqueueRoutingHandlerRetryProtectionWarning(ctx context.Context, q *sqlc.Queries, tx pgx.Tx,
	warning sqlc.ClaimReleaseEventRoutingHandlerRetryProtectionWarningRow, count int, now time.Time,
) error {
	selectionID, batchID := uuidString(warning.SelectionID), uuidString(warning.BatchID)
	incidentID, deploymentID := uuidString(warning.IncidentID), uuidString(warning.DeploymentID)
	eventID := uuid.NewSHA1(uuid.NameSpaceURL, []byte(api.ReleaseEventRoutingHandlerRetryProtectionExpiringWebhook+":"+selectionID)).String()
	body, err := json.Marshal(api.ReleaseEventRoutingHandlerRetryProtectionExpiringWebhookPayload{
		EventID: eventID, SelectionID: selectionID, BatchID: batchID, IncidentID: incidentID, DeploymentID: deploymentID,
		TargetDeploymentID: uuidString(warning.TargetDeploymentID), ObservedAt: now.UTC(),
		ReceiptProtectionUntil: timeFromPgtype(warning.ReceiptProtectionUntil).UTC(), ProtectedItemCount: count,
		ResultsURL:   api.ReleaseEventRoutingHandlerRetrySelectionURL(deploymentID, incidentID, batchID, selectionID),
		DashboardURL: api.ReleaseEventRoutingHandlerRetryProtectionDashboardURL(deploymentID, incidentID, batchID, selectionID),
	})
	if err != nil {
		return err
	}
	// The outbox insert and selection marker commit in the same transaction.
	return q.EnqueueAppWebhookNotification(ctx, tx, sqlc.EnqueueAppWebhookNotificationParams{
		AccountID: uuidString(warning.AccountID), AppID: uuidString(warning.AppID), SourceID: eventID,
		Event: api.ReleaseEventRoutingHandlerRetryProtectionExpiringWebhook, Payload: body,
	})
}
