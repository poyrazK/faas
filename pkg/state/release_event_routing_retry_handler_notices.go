package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ReleaseEventRoutingRetryHandlerNoticeStore interface {
	ProcessNextReleaseEventRoutingRetryHandlerNotice(context.Context, time.Time) (bool, error)
}

func (s *PgStore) ProcessNextReleaseEventRoutingRetryHandlerNotice(ctx context.Context, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	notice, err := q.ClaimReleaseEventRoutingRetryHandlerNotice(ctx, tx, pgtypeFromTime(now))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim routing retry handler notice: %w", err)
	}
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
		AccountID: notice.AccountID, AppID: notice.AppID, DeploymentID: notice.DeploymentID, IncidentID: notice.IncidentID,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("read routing retry handler notice scope: %w", err)
	}
	if err == nil && scope.PublisherOrgID == notice.PublisherOrgID {
		if err := enqueueRoutingRetryHandlerNotice(ctx, q, tx, notice); err != nil {
			return false, fmt.Errorf("enqueue routing retry handler notice: %w", err)
		}
	}
	// Admit the outbox event and acknowledge this notice in the same transaction.
	if err := q.MarkReleaseEventRoutingRetryHandlerNoticeProcessed(ctx, tx, sqlc.MarkReleaseEventRoutingRetryHandlerNoticeProcessedParams{
		BatchID: notice.BatchID, Position: notice.Position,
	}); err != nil {
		return false, fmt.Errorf("mark routing retry handler notice processed: %w", err)
	}
	return true, tx.Commit(ctx)
}

func enqueueRoutingRetryHandlerNotice(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, notice sqlc.ClaimReleaseEventRoutingRetryHandlerNoticeRow) error {
	batchID, incidentID, deploymentID := uuidString(notice.BatchID), uuidString(notice.IncidentID), uuidString(notice.DeploymentID)
	position := int(notice.Position) + 1
	eventID := uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale:release-event-routing-retry-handler:"+batchID+":"+strconv.Itoa(position))).String()
	finished := timeFromPgtype(notice.ReplayRecordedAt).UTC()
	body, err := json.Marshal(api.ReleaseEventRoutingRetryHandlerFinishedWebhookPayload{
		EventID: eventID, BatchID: batchID, IncidentID: incidentID, DeploymentID: deploymentID, FinishedAt: finished,
		Item: api.ReleaseEventRoutingRetryHandlerFinishedItem{
			Position: position, JobID: uuidString(notice.JobID), AcceptanceID: strconv.FormatInt(notice.OutboxID, 10),
			AcceptedAt: timeFromPgtype(notice.AcceptedAt), RoutingGeneration: strconv.FormatInt(notice.RoutingGeneration, 10),
		},
		Original: api.ReleaseEventRoutingRetryBatchHandlerReplay{
			InvocationID: uuidString(notice.OriginalInvocationID),
			Execution: releaseEventRecoveryExecution(sqlc.ReleaseEventRecoveryExecutionsRow{
				TerminalState: notice.OriginalState.String, TerminalAttempts: notice.OriginalAttempts.Int32,
				CompletedAt: notice.OriginalCompletedAt, RecordedAt: notice.OriginalRecordedAt,
			}, finished),
		},
		Replay: api.ReleaseEventRoutingRetryBatchHandlerReplay{
			InvocationID: uuidString(notice.ReplayInvocationID),
			Execution: releaseEventRecoveryExecution(sqlc.ReleaseEventRecoveryExecutionsRow{
				TerminalState: notice.ReplayState.String, TerminalAttempts: notice.ReplayAttempts.Int32,
				CompletedAt: notice.ReplayCompletedAt, RecordedAt: notice.ReplayRecordedAt,
			}, finished),
		},
		ResultsURL: api.ReleaseEventRoutingRetryBatchURL(deploymentID, incidentID, batchID),
	})
	if err != nil {
		return err
	}
	return q.EnqueueAppWebhookNotification(ctx, tx, sqlc.EnqueueAppWebhookNotificationParams{
		AccountID: uuidString(notice.AccountID), AppID: uuidString(notice.AppID), SourceID: eventID,
		Event: api.ReleaseEventRoutingRetryHandlerFinishedWebhook, Payload: body,
	})
}
