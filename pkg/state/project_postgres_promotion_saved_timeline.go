package state

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const postgresPromotionTimelineSchemaVersion = 1

func savedPostgresPromotionTimelineFollowUp(project, environment, promotionID string) *api.PostgresPromotionTimelineCall {
	return &api.PostgresPromotionTimelineCall{
		Tool: api.PostgresPromotionTimelineTool,
		Arguments: api.PostgresPromotionTimelineArguments{
			Project: project, Environment: environment, PromotionID: promotionID, Saved: true, ByBinding: true,
		},
	}
}

func savePostgresPromotionTimeline(ctx context.Context, tx pgx.Tx, promotion pgtype.UUID, row sqlc.SavePostgresPromotionCaptureRow) error {
	env := ProjectEnvironment{ID: row.EnvironmentID, ProjectID: row.ProjectID, Slug: row.ToEnvironment}
	snapshot := api.PostgresPromotionTimelineSnapshot{
		Status: "saved", Code: "timeline_saved", SchemaVersion: postgresPromotionTimelineSchemaVersion,
		SavedAt: timestamptzToTimePtr(row.CapturedAt), ExpiresAt: timestamptzToTimePtr(row.ExpiresAt),
	}
	var report api.PostgresPromotionTimeline
	// Keep the comparison and alert path usable if an auxiliary timeline
	// source fails. Rolling back the savepoint leaves the finalized row locked.
	err := pgx.BeginFunc(ctx, tx, func(sub pgx.Tx) error {
		var err error
		report, err = readLivePostgresPromotionTimeline(ctx, sub, env, row.OrgID, promotion.String(), true, row.CapturedAt.Time.UTC())
		return err
	})
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		slog.WarnContext(ctx, "could not capture PostgreSQL promotion timeline", "promotion_id", promotion.String(), "err", err)
		report = api.PostgresPromotionTimeline{}
		snapshot.Status, snapshot.Code = "unavailable", "timeline_capture_unavailable"
	}
	report.Snapshot = &snapshot
	if breakdown := report.Sources.QueryErrors.ByBinding; breakdown != nil {
		for _, group := range breakdown.Groups {
			for _, window := range []*api.PostgresPromotionTimelineBindingWindow{group.Before, group.After} {
				if window != nil {
					window.FollowUp = nil
				}
			}
		}
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	return sqlc.New().SavePostgresPromotionTimeline(ctx, tx, sqlc.SavePostgresPromotionTimelineParams{PromotionID: promotion, Timeline: raw})
}

func (s *PgStore) PostgresPromotionSavedTimeline(ctx context.Context, env ProjectEnvironment, orgID, promotionID string, byBinding bool, now time.Time) (api.PostgresPromotionTimeline, error) {
	row, err := readPostgresPromotionCapture(ctx, s.pool, env.ID, orgID, promotionID, true, now)
	if err != nil {
		return api.PostgresPromotionTimeline{}, err
	}
	history := projectPostgresPromotionHistoryItem(row, now)
	saved := storedPostgresPromotionTimeline(row, history)
	if saved.Snapshot.Status == "saved" {
		// Resolve display slugs at read time while keeping the captured evidence intact.
		saved.Project, saved.Environment = row.ProjectSlug, row.Environment
		if !byBinding {
			saved.Sources.QueryErrors.ByBinding = nil
		}
		return saved, nil
	}
	report, err := promotionTimelineFromCapture(env, row, now)
	report.Events = report.Events[:0]
	report.Snapshot = saved.Snapshot
	return report, err
}

// Both history and the exact read validate the stored header. History projects
// only that header in SQL so a page does not load each promotion's evidence.
func storedPostgresPromotionTimeline(row sqlc.ListPostgresPromotionCaptureHistoryRow, history api.PostgresPromotionCaptureHistoryItem) api.PostgresPromotionTimeline {
	snapshot := &api.PostgresPromotionTimelineSnapshot{Status: "not_recorded", Code: "timeline_not_recorded", ExpiresAt: history.ExpiresAt}
	switch {
	case history.Status == "expired":
		snapshot.Status, snapshot.Code = "expired", "timeline_retention_expired"
	case row.DatabaseID != "" && row.DatabaseAccountID == "":
		snapshot.Status, snapshot.Code = "unavailable", "captured_database_owner_changed"
	case len(row.SavedTimeline) > 0:
		var report api.PostgresPromotionTimeline
		switch {
		case json.Unmarshal(row.SavedTimeline, &report) != nil || report.Snapshot == nil:
			snapshot.Status, snapshot.Code = "unavailable", "timeline_snapshot_unreadable"
		case report.Snapshot.SchemaVersion != postgresPromotionTimelineSchemaVersion:
			snapshot.Status, snapshot.Code = "unavailable", "timeline_snapshot_version_unsupported"
		case report.Snapshot.Status == "unavailable":
			snapshot = report.Snapshot
		case report.Snapshot.Status == "saved" && report.PromotionID == row.PromotionID && report.EnvironmentID == row.EnvironmentID &&
			report.ProjectID == row.ProjectID && report.DatabaseID == row.DatabaseID:
			return report
		default:
			snapshot.Status, snapshot.Code = "unavailable", "timeline_snapshot_identity_mismatch"
		}
	case history.Status == "pending":
		snapshot.Status, snapshot.Code = "pending", "timeline_waiting_for_capture"
	case history.Status == "unavailable":
		snapshot.Status, snapshot.Code = "unavailable", "timeline_capture_unavailable"
	}
	return api.PostgresPromotionTimeline{Snapshot: snapshot}
}
