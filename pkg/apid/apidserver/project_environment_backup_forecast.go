package apidserver

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func prepareEnvironmentBackupForecast(row api.ProjectEnvironmentBackupDatabase, startKnown bool) bool {
	timing := row.ScheduleTiming
	if timing == nil || timing.NextRunAt == nil || timing.FreshUntil == nil {
		return false
	}
	reason := backupCompletionUnknownReason(*timing.VerifyAfterDelivery,
		startKnown && timing.ActiveRefreshID == "" && timing.NextRunAt.After(row.BackupCheck.EvaluatedAt))
	timing.CompletionForecast = &api.ProjectEnvironmentBackupCompletionForecast{Status: "unknown", Reason: reason}
	return reason == api.BackupCompletionUnavailable
}

func backupCompletionUnknownReason(automatic, knownStart bool) string {
	if !automatic {
		return api.BackupCompletionManual
	}
	if !knownStart {
		return api.BackupCompletionStartUnknown
	}
	return api.BackupCompletionUnavailable
}

type backupScheduleProjection struct {
	seconds       []float64
	unknownReason string
}

func readBackupScheduleProjection(ctx context.Context, db sqlc.DBTX, orgID string, evaluatedAt time.Time, schedule sqlc.ReadEnvironmentPostgresBackupRefreshesRow) backupScheduleProjection {
	reason := backupCompletionUnknownReason(schedule.VerifyAfterDelivery,
		schedule.ScheduledStartKnown && !schedule.ActiveRefreshID.Valid && schedule.NextRunAt.Time.After(evaluatedAt))
	if reason == api.BackupCompletionUnavailable {
		history, err := readEnvironmentBackupTimingHistory(ctx, db, orgID, evaluatedAt, []pgtype.UUID{schedule.DatabaseID})
		if err == nil && len(history) == 1 {
			return backupScheduleProjection{seconds: history[0].DurationSeconds}
		}
	}
	return backupScheduleProjection{unknownReason: reason}
}

func (p backupScheduleProjection) forecast(proposedAt, expiry time.Time) *api.ProjectEnvironmentBackupCompletionForecast {
	if p.unknownReason != "" {
		return &api.ProjectEnvironmentBackupCompletionForecast{Status: "unknown", Reason: p.unknownReason}
	}
	timing := api.ProjectEnvironmentBackupScheduleTiming{NextRunAt: &proposedAt, FreshUntil: &expiry}
	return timing.ForecastCompletion(p.seconds)
}

func readEnvironmentBackupForecasts(ctx context.Context, db sqlc.DBTX, orgID string, evaluatedAt time.Time, ids []pgtype.UUID, rows map[string]*api.ProjectEnvironmentBackupDatabase) {
	history, err := readEnvironmentBackupTimingHistory(ctx, db, orgID, evaluatedAt, ids)
	if err != nil {
		return
	}
	for _, record := range history {
		timing := rows[record.DatabaseID.String()].ScheduleTiming
		timing.CompletionForecast = timing.ForecastCompletion(record.DurationSeconds)
	}
}

func readEnvironmentBackupTimingHistory(ctx context.Context, db sqlc.DBTX, orgID string, evaluatedAt time.Time, ids []pgtype.UUID) ([]sqlc.ReadNativePostgresScheduledBackupTimingsRow, error) {
	tx, ok := db.(pgx.Tx)
	if !ok {
		return nil, api.ErrCapacity("Scheduled backup timing history is unavailable.")
	}
	params := sqlc.ReadNativePostgresScheduledBackupTimingsParams{
		OrgID: orgID, DatabaseIds: ids, EvaluatedAt: pgtype.Timestamptz{Time: evaluatedAt, Valid: true},
	}
	var history []sqlc.ReadNativePostgresScheduledBackupTimingsRow
	// Timing is advisory. A failed history query leaves the backup verdict
	// and its evidence available through the surrounding snapshot.
	err := pgx.BeginFunc(ctx, tx, func(snapshot pgx.Tx) error {
		var err error
		history, err = sqlc.New().ReadNativePostgresScheduledBackupTimings(ctx, snapshot, params)
		return err
	})
	return history, err
}
