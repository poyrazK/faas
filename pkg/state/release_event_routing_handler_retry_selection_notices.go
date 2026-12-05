package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ReleaseEventRoutingHandlerRetrySelectionNoticeStore interface {
	ProcessNextReleaseEventRoutingHandlerRetrySelectionNotice(context.Context, time.Time) (bool, error)
}

func (s *PgStore) ProcessNextReleaseEventRoutingHandlerRetrySelectionNotice(ctx context.Context, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer rollbackOrgAccess(ctx, tx)
	q := sqlc.New()
	notice, err := q.ClaimReleaseEventRoutingHandlerRetrySelectionNotice(ctx, tx, pgtypeFromTime(now))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim routing handler selection notice: %w", err)
	}
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
		AccountID: notice.AccountID, AppID: notice.AppID, DeploymentID: notice.DeploymentID, IncidentID: notice.IncidentID,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("read routing handler selection notice scope: %w", err)
	}
	if err == nil && scope.PublisherOrgID == notice.PublisherOrgID {
		rows, err := readRoutingHandlerRetrySelectionRows(ctx, q, tx, scope, notice.BatchID, notice.SelectionID, pgtype.Int4{})
		if err != nil && !errors.Is(err, ErrNotFound) {
			return false, fmt.Errorf("read routing handler selection outcomes: %w", err)
		}
		if err == nil {
			selection := buildRoutingHandlerRetrySelection(rows, now)
			if selection.Counts == nil {
				next := now.Add(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
				if err := q.DeferReleaseEventRoutingHandlerRetrySelectionNotice(ctx, tx, sqlc.DeferReleaseEventRoutingHandlerRetrySelectionNoticeParams{
					SelectionID: notice.SelectionID, NextCheckAt: pgtypeFromTime(next),
				}); err != nil {
					return false, fmt.Errorf("defer routing handler selection notice: %w", err)
				}
				return true, tx.Commit(ctx)
			}
			if err := enqueueRoutingHandlerSelectionNotice(ctx, q, tx, notice, *selection.Counts, now); err != nil {
				return false, fmt.Errorf("enqueue routing handler selection notice: %w", err)
			}
		}
	}
	// Commit outbox admission and the notice acknowledgement together.
	if err := q.MarkReleaseEventRoutingHandlerRetrySelectionNoticeProcessed(ctx, tx, notice.SelectionID); err != nil {
		return false, fmt.Errorf("mark routing handler selection notice processed: %w", err)
	}
	return true, tx.Commit(ctx)
}

func enqueueRoutingHandlerSelectionNotice(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, notice sqlc.ClaimReleaseEventRoutingHandlerRetrySelectionNoticeRow,
	counts api.ReleaseEventRoutingHandlerRetrySelectionOutcomeCounts, now time.Time,
) error {
	selectionID, batchID := uuidString(notice.SelectionID), uuidString(notice.BatchID)
	incidentID, deploymentID := uuidString(notice.IncidentID), uuidString(notice.DeploymentID)
	eventID := uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale:release-event-routing-handler-retry-selection:"+selectionID)).String()
	body, err := json.Marshal(api.ReleaseEventRoutingHandlerRetrySelectionFinishedWebhookPayload{
		EventID: eventID, SelectionID: selectionID, BatchID: batchID, IncidentID: incidentID, DeploymentID: deploymentID,
		FinishedAt: now.UTC(), Counts: counts,
		ResultsURL:   api.ReleaseEventRoutingHandlerRetrySelectionURL(deploymentID, incidentID, batchID, selectionID),
		DashboardURL: api.ReleaseEventRoutingHandlerRetrySelectionDashboardURL(deploymentID, incidentID, batchID, selectionID),
	})
	if err != nil {
		return err
	}
	return q.EnqueueAppWebhookNotification(ctx, tx, sqlc.EnqueueAppWebhookNotificationParams{
		AccountID: uuidString(notice.AccountID), AppID: uuidString(notice.AppID), SourceID: eventID,
		Event: api.ReleaseEventRoutingHandlerRetrySelectionFinishedWebhook, Payload: body,
	})
}
