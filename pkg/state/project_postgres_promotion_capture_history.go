package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type PostgresPromotionCaptureHistoryReader interface {
	PostgresPromotionCaptureHistory(context.Context, string, string, []string, time.Time) (map[string]api.PostgresPromotionCaptureHistoryItem, error)
}

func (s *PgStore) PostgresPromotionCaptureHistory(ctx context.Context, environmentID, orgID string, promotionIDs []string, now time.Time) (map[string]api.PostgresPromotionCaptureHistoryItem, error) {
	ids := make([]pgtype.UUID, 0, len(promotionIDs))
	for _, id := range promotionIDs {
		ids = append(ids, mustPgUUID(id))
	}
	rows, err := sqlc.New().ListPostgresPromotionCaptureHistory(ctx, s.pool, sqlc.ListPostgresPromotionCaptureHistoryParams{
		EnvironmentID: mustPgUUID(environmentID), OrgID: mustPgUUID(orgID), PromotionIds: ids, CheckedAt: pgTime(now),
		IncludeTimelineSummary: true,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	items := make(map[string]api.PostgresPromotionCaptureHistoryItem, len(rows))
	for _, row := range rows {
		item := projectPostgresPromotionHistoryItem(row, now)
		saved := storedPostgresPromotionTimeline(row, item)
		item.SavedTimeline = &api.PostgresPromotionCaptureTimeline{Snapshot: *saved.Snapshot}
		if saved.Snapshot.Status == "saved" {
			item.SavedTimeline.FollowUp = savedPostgresPromotionTimelineFollowUp(row.ProjectSlug, row.Environment, row.PromotionID)
		}
		items[row.PromotionID] = item
	}
	return items, nil
}

func projectPostgresPromotionHistoryItem(row sqlc.ListPostgresPromotionCaptureHistoryRow, now time.Time) api.PostgresPromotionCaptureHistoryItem {
	item := api.PostgresPromotionCaptureHistoryNotRecorded()
	item.DecidedAt = timestamptzToTimePtr(row.DecidedAt)
	item.ExpiresAt = timestamptzToTimePtr(row.ExpiresAt)
	if item.ExpiresAt == nil {
		item.ExpiresAt = timestamptzToTimePtr(row.DecisionExpiresAt)
	}
	if item.ExpiresAt != nil && !now.Before(*item.ExpiresAt) {
		item.Status, item.Code = "expired", "capture_retention_expired"
		return item
	}
	if !row.ReadyAt.Valid {
		switch row.DecisionCode {
		case "":
		case "capture_scheduled":
			item.Status, item.Code = "unavailable", "capture_unavailable"
		default:
			item.Status, item.Code = "skipped", row.DecisionCode
		}
		return item
	}

	item.DatabaseID = row.DatabaseID
	item.CapturedAt = timestamptzToTimePtr(row.CapturedAt)
	item.RegressionNotification = postgresPromotionQueryNotification(
		row.PromotionID, row.AlertStatus, row.NotificationCode, row.DeliveryID, row.DeliveryStatus, row.DeliveryAttempt)
	switch {
	case item.CapturedAt == nil:
		item.Status, item.Code = "pending", "capture_pending"
		if now.Before(row.ReadyAt.Time) {
			item.Code = "waiting_for_samples"
		}
		if row.NextAttemptAt.Valid && row.NextAttemptAt.Time.After(now) {
			item.RetryAt = timestamptzToTimePtr(row.NextAttemptAt)
		}
		return item
	case row.CaptureResultStatus == "compared":
		item.Status, item.ComparisonOutcome = "captured", "no_slower_queries"
		if row.HasSlowerQueries {
			item.ComparisonOutcome = "slower_queries"
		}
	default:
		item.Status, item.ComparisonOutcome = "insufficient_evidence", "insufficient_evidence"
	}
	item.Code = row.CaptureResultCode
	if item.Code == "" {
		item.Code = item.Status
	}
	if row.FollowUpApp != "" {
		item.FollowUp = &api.PostgresPromotionQueryIncidentCall{
			Tool: api.PostgresPromotionQueryIncidentTool,
			Arguments: api.PostgresPromotionQueryIncidentArguments{
				App: row.FollowUpApp, Project: row.ProjectSlug, Environment: row.Environment,
				Database: row.DatabaseID, PromotionID: row.PromotionID,
			},
		}
	}
	return item
}

var _ PostgresPromotionCaptureHistoryReader = (*PgStore)(nil)
