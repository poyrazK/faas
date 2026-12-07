package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ restoreDrillScheduleStore = (*PostgresStore)(nil)

func restoreDrillScheduleFromSQL(row sqlc.ManagedPostgresRestoreDrillSchedule) restoreDrillSchedule {
	return restoreDrillSchedule{
		sourceID: databaseUUID(row.SourceDatabaseID), account: databaseUUID(row.AccountID), org: databaseUUID(row.OrgID),
		subject: databaseUUID(row.PolicySubjectID), id: databaseUUID(row.ScheduleID), lastRunID: databaseUUID(row.LastRunID),
		everySeconds: int(row.EverySeconds), expectTable: row.ExpectTable,
		nextDue: row.NextDueAt.Time.UTC(), retryAt: row.RetryAt.Time.UTC(), code: row.Code, nextAction: row.NextAction,
	}
}

func (s *PostgresStore) getRestoreDrillSchedule(ctx context.Context, source Database) (restoreDrillSchedule, error) {
	row, err := sqlc.New().ReadManagedPostgresRestoreDrillSchedule(ctx, s.catalog, sqlc.ReadManagedPostgresRestoreDrillScheduleParams{
		SourceDatabaseID: databaseNullableUUID(source.ID), AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
	})
	return restoreDrillScheduleFromSQL(row), mapPostgresError(err)
}

func (s *PostgresStore) setRestoreDrillSchedule(ctx context.Context, schedule restoreDrillSchedule) error {
	admitted, err := sqlc.New().SetManagedPostgresRestoreDrillSchedule(ctx, s.catalog, sqlc.SetManagedPostgresRestoreDrillScheduleParams{
		SourceDatabaseID: databaseNullableUUID(schedule.sourceID), AccountID: databaseNullableUUID(schedule.account), OrgID: databaseNullableUUID(schedule.org),
		PolicySubjectID: databaseNullableUUID(schedule.subject), ScheduleID: databaseNullableUUID(schedule.id), EverySeconds: int32(schedule.everySeconds),
		ExpectTable: schedule.expectTable, NextDueAt: databaseNullableTime(schedule.nextDue),
	})
	if err == nil && !admitted {
		return ErrNotReady
	}
	return mapPostgresError(err)
}

func (s *PostgresStore) deleteRestoreDrillSchedule(ctx context.Context, source Database) error {
	err := sqlc.New().DeleteManagedPostgresRestoreDrillSchedule(ctx, s.catalog, sqlc.DeleteManagedPostgresRestoreDrillScheduleParams{
		SourceDatabaseID: databaseNullableUUID(source.ID), AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
	})
	return mapPostgresError(err)
}

func (s *PostgresStore) dueRestoreDrillSchedules(ctx context.Context, now time.Time, limit int) ([]restoreDrillSchedule, error) {
	rows, err := sqlc.New().ListDueManagedPostgresRestoreDrillSchedules(ctx, s.catalog, sqlc.ListDueManagedPostgresRestoreDrillSchedulesParams{
		AsOf: databaseNullableTime(now), RowLimit: int32(limit),
	})
	if err != nil {
		return nil, mapPostgresError(err)
	}
	schedules := make([]restoreDrillSchedule, 0, len(rows))
	for _, row := range rows {
		schedules = append(schedules, restoreDrillScheduleFromSQL(row))
	}
	return schedules, nil
}

func (s *PostgresStore) deferRestoreDrillSchedule(ctx context.Context, schedule restoreDrillSchedule, retryAt time.Time, code, nextAction string) error {
	err := sqlc.New().DeferManagedPostgresRestoreDrillSchedule(ctx, s.catalog, sqlc.DeferManagedPostgresRestoreDrillScheduleParams{
		SourceDatabaseID: databaseNullableUUID(schedule.sourceID), ScheduleID: databaseNullableUUID(schedule.id),
		ExpectedDueAt: databaseNullableTime(schedule.nextDue), ExpectedRetryAt: databaseNullableTime(schedule.retryAt),
		NewRetryAt: databaseNullableTime(retryAt), Code: code, NextAction: nextAction,
	})
	return mapPostgresError(err)
}

func (s *PostgresStore) insertScheduledRestoreDrill(ctx context.Context, r restoreDrillRun, limit int, schedule restoreDrillSchedule, nextDue time.Time) (bool, error) {
	return s.reserveRestoreDrill(ctx, r, limit, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		q := sqlc.New()
		// Advance the schedule in the transaction that reserves the run.
		// A concurrent disable, update or successful enqueue invalidates this slot.
		sourceID := databaseNullableUUID(schedule.sourceID)
		// Lock the source before the schedule, in the same order as deletion.
		var ready int
		err := tx.QueryRow(ctx, "SELECT 1 FROM managed_postgres_databases WHERE id=$1 AND state='ready' FOR SHARE", sourceID).Scan(&ready)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, mapPostgresError(err)
		}
		count, err := q.AdvanceManagedPostgresRestoreDrillSchedule(ctx, tx, sqlc.AdvanceManagedPostgresRestoreDrillScheduleParams{
			SourceDatabaseID: sourceID, ScheduleID: databaseNullableUUID(schedule.id),
			ExpectedDueAt: databaseNullableTime(schedule.nextDue), ExpectedRetryAt: databaseNullableTime(schedule.retryAt),
			NewDueAt: databaseNullableTime(nextDue), LastRunID: databaseNullableUUID(r.RunID),
		})
		if err != nil || count == 0 {
			return false, mapPostgresError(err)
		}
		pending, err := q.ManagedPostgresSourceHasOutstandingRestoreDrill(ctx, tx, sourceID)
		if err != nil {
			return false, mapPostgresError(err)
		}
		if pending {
			return false, errRestoreDrillAlreadyPending
		}
		used, err := s.countBranchAllowanceOwner(ctx, tx, Database{AccountID: r.account, OrgID: r.org})
		if err != nil {
			return false, mapPostgresError(err)
		}
		if used >= int64(limit) {
			return false, ErrBranchLimit
		}
		return true, nil
	})
}
