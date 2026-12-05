package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ReleaseEventRoutingRecoveryNoticeStore interface {
	ProcessNextReleaseEventRoutingRecoveryNotice(context.Context) (bool, error)
}

// ProcessNextReleaseEventRoutingRecoveryNotice atomically commits the webhook
// and acknowledges the pending outcome, including for publishers without matching hooks.
func (s *PgStore) ProcessNextReleaseEventRoutingRecoveryNotice(ctx context.Context) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin release event routing recovery notice: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	row, err := q.ClaimReleaseEventRoutingRecoveryNotice(ctx, tx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim release event routing recovery notice: %w", err)
	}
	if row.ShouldNotify {
		if err := enqueueRoutingRecoveryNotice(ctx, q, tx, row); err != nil {
			return false, err
		}
	}
	if row.Legacy {
		err = q.ConsumeReleaseEventRoutingRecoveryNotice(ctx, tx, sqlc.ConsumeReleaseEventRoutingRecoveryNoticeParams{
			JobID: row.JobID, OutboxID: row.OutboxID,
		})
	} else {
		err = q.MarkReleaseEventRoutingRecoveryOutcomeProcessed(ctx, tx, sqlc.MarkReleaseEventRoutingRecoveryOutcomeProcessedParams{
			JobID: row.JobID, OutboxID: row.OutboxID,
		})
	}
	if err != nil {
		return false, fmt.Errorf("acknowledge release event routing recovery notice: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit release event routing recovery notice: %w", err)
	}
	return true, nil
}

func enqueueRoutingRecoveryNotice(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, row sqlc.ClaimReleaseEventRoutingRecoveryNoticeRow) error {
	jobID, watchID := uuidString(row.JobID), uuidString(row.WatchID)
	deploymentID, incidentID := uuidString(row.DeploymentID), uuidString(row.IncidentID)
	payload := api.ReleaseEventRoutingRecoveryFinishedWebhookPayload{
		WatchID: watchID, IncidentID: incidentID, DeploymentID: deploymentID, JobID: jobID,
		EventSource: row.EventSource, EventID: row.EventID, AcceptedAt: row.AcceptedAt.Time.UTC(),
		Stage: row.Stage, RoutingReason: eventHistoryText(row.RoutingReason, api.EventRoutingHistoryCodeMaxBytes),
		Outcome: row.Outcome, Attempts: int(row.Attempts), CompletedAt: timestamptzToTimePtr(row.CompletedAt), RecordedAt: row.RecordedAt.Time.UTC(),
		ItemURL: api.EventReplayBackfillItemURL(jobID, row.OutboxID), ReviewURL: api.ReleaseEventRoutingReceiptReviewURL(deploymentID, incidentID, watchID),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal release event routing recovery notice: %w", err)
	}
	key := "gregale:release-event-routing-recovery:" + jobID + ":" + strconv.FormatInt(row.OutboxID, 10)
	if err := q.EnqueueAppWebhookNotification(ctx, tx, sqlc.EnqueueAppWebhookNotificationParams{
		AccountID: uuidString(row.AccountID), AppID: uuidString(row.AppID), SourceID: uuid.NewSHA1(uuid.NameSpaceURL, []byte(key)).String(),
		Event: api.ReleaseEventRoutingRecoveryFinishedWebhook, Payload: body,
	}); err != nil {
		return fmt.Errorf("enqueue release event routing recovery notice: %w", err)
	}
	return nil
}
