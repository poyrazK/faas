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

type ReleaseEventRoutingRetryBatchNoticeStore interface {
	ProcessNextReleaseEventRoutingRetryBatchNotice(context.Context, time.Time) (bool, error)
}

func (s *PgStore) ProcessNextReleaseEventRoutingRetryBatchNotice(ctx context.Context, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	notice, err := q.ClaimReleaseEventRoutingRetryBatchNotice(ctx, tx, pgtypeFromTime(now))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim routing retry batch notice: %w", err)
	}
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
		AccountID: notice.AccountID, AppID: notice.AppID, DeploymentID: notice.DeploymentID, IncidentID: notice.IncidentID,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("read routing retry batch notice scope: %w", err)
	}
	if err == nil && scope.PublisherOrgID == notice.PublisherOrgID {
		rows, err := q.ListReleaseEventRoutingRetryBatchItems(ctx, tx, sqlc.ListReleaseEventRoutingRetryBatchItemsParams{
			IncidentID: notice.IncidentID, BatchID: notice.BatchID,
		})
		if err != nil {
			return false, fmt.Errorf("read routing retry batch outcomes: %w", err)
		}
		counts, settled := routingRetryBatchOutcomeCounts(rows, now)
		if !settled {
			err = q.DeferReleaseEventRoutingRetryBatchNotice(ctx, tx, sqlc.DeferReleaseEventRoutingRetryBatchNoticeParams{
				BatchID: notice.BatchID, NextCheckAt: pgtypeFromTime(now.Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)),
			})
			if err != nil {
				return false, err
			}
			return true, tx.Commit(ctx)
		}
		if counts.Total > 0 {
			if err := enqueueRoutingRetryBatchNotice(ctx, q, tx, notice, counts, now); err != nil {
				return false, err
			}
		}
	}
	// Acknowledge in the same transaction as outbox admission. Relaying or
	// retrying an admitted event cannot produce a second batch notification.
	if err := q.MarkReleaseEventRoutingRetryBatchNoticeProcessed(ctx, tx, notice.BatchID); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func routingRetryBatchOutcomeCounts(rows []sqlc.ListReleaseEventRoutingRetryBatchItemsRow, now time.Time) (api.ReleaseEventRoutingRetryBatchOutcomeCounts, bool) {
	counts := api.ReleaseEventRoutingRetryBatchOutcomeCounts{Total: len(rows)}
	for _, row := range rows {
		switch row.State {
		case "pending", "waiting":
			return counts, false
		case "stopped":
			if row.Reason == "cancelled_by_operator" {
				counts.Cancelled++
			} else {
				counts.Stopped++
			}
		case "queued":
			delivery := routingRetryBatchDelivery(row, now)
			switch delivery.Status {
			case api.ReleaseEventRoutingRecoveryRoutingPending, api.ReleaseEventRoutingRecoveryHandlerPending:
				return counts, false
			case api.ReleaseEventRoutingRecoveryRoutingTerminal:
				switch delivery.RoutingState {
				case "cancelled":
					counts.Cancelled++
				case "filtered":
					counts.Filtered++
				default:
					counts.RoutingFailed++
				}
			case api.ReleaseEventRoutingRecoveryHandlerTerminal:
				switch delivery.Execution.State {
				case "succeeded":
					counts.Succeeded++
				case "cancelled":
					counts.Cancelled++
				default:
					counts.HandlerFailed++
				}
			default:
				if row.InvocationState == string(InvocationPending) || row.InvocationState == string(InvocationDispatching) {
					return counts, false
				}
				counts.Unavailable++
			}
		default:
			counts.Unavailable++
		}
	}
	return counts, true
}

func enqueueRoutingRetryBatchNotice(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, notice sqlc.ClaimReleaseEventRoutingRetryBatchNoticeRow,
	counts api.ReleaseEventRoutingRetryBatchOutcomeCounts, now time.Time,
) error {
	batchID, incidentID, deploymentID := uuidString(notice.BatchID), uuidString(notice.IncidentID), uuidString(notice.DeploymentID)
	eventID := uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale:release-event-routing-retry-batch:"+batchID)).String()
	body, err := json.Marshal(api.ReleaseEventRoutingRetryBatchFinishedWebhookPayload{
		EventID: eventID, BatchID: batchID, IncidentID: incidentID, DeploymentID: deploymentID, FinishedAt: now.UTC(), Counts: counts,
		ResultsURL: api.ReleaseEventRoutingRetryBatchURL(deploymentID, incidentID, batchID),
	})
	if err != nil {
		return err
	}
	return q.EnqueueAppWebhookNotification(ctx, tx, sqlc.EnqueueAppWebhookNotificationParams{
		AccountID: uuidString(notice.AccountID), AppID: uuidString(notice.AppID), SourceID: eventID,
		Event: api.ReleaseEventRoutingRetryBatchFinishedWebhook, Payload: body,
	})
}
