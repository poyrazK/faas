package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ restoreDrillScheduleStore = (*PostgresStore)(nil)

func restoreDrillScheduleFromSQL(row sqlc.ManagedPostgresRestoreDrillSchedule) restoreDrillSchedule {
	return restoreDrillSchedule{
		sourceID: databaseUUID(row.SourceDatabaseID), account: databaseUUID(row.AccountID), org: databaseUUID(row.OrgID),
		subject: databaseUUID(row.PolicySubjectID), id: databaseUUID(row.ScheduleID), lastRunID: databaseUUID(row.LastRunID),
		everySeconds: int(row.EverySeconds), expectTable: row.ExpectTable, checkDefinitions: row.CheckDefinitions,
		nextDue: row.NextDueAt.Time.UTC(), retryAt: row.RetryAt.Time.UTC(), revisionStartedAt: row.RevisionStartedAt.Time.UTC(),
		code: row.Code, nextAction: row.NextAction,
	}
}

func (s *PostgresStore) getRestoreDrillSchedule(ctx context.Context, source Database) (restoreDrillSchedule, error) {
	row, err := sqlc.New().ReadManagedPostgresRestoreDrillSchedule(ctx, s.catalog, sqlc.ReadManagedPostgresRestoreDrillScheduleParams{
		SourceDatabaseID: databaseNullableUUID(source.ID), AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
	})
	return restoreDrillScheduleFromSQL(row), mapPostgresError(err)
}

func (s *PostgresStore) setRestoreDrillSchedule(ctx context.Context, schedule restoreDrillSchedule, createOnly bool) error {
	outcome, err := sqlc.New().SetManagedPostgresRestoreDrillSchedule(ctx, s.catalog, sqlc.SetManagedPostgresRestoreDrillScheduleParams{
		SourceDatabaseID: databaseNullableUUID(schedule.sourceID), AccountID: databaseNullableUUID(schedule.account), OrgID: databaseNullableUUID(schedule.org),
		PolicySubjectID: databaseNullableUUID(schedule.subject), ScheduleID: databaseNullableUUID(schedule.id), EverySeconds: int32(schedule.everySeconds),
		ExpectTable: schedule.expectTable, NextDueAt: databaseNullableTime(schedule.nextDue), CheckDefinitions: schedule.checkDefinitions,
		CreateOnly: createOnly,
	})
	if err != nil {
		return mapPostgresError(err)
	}
	switch outcome {
	case "accepted":
		return nil
	case "already_configured":
		return ErrRestoreDrillScheduleAlreadyConfigured
	default:
		return ErrNotReady
	}
}

func (s *PostgresStore) updateRestoreDrillSchedule(ctx context.Context, revision string, schedule restoreDrillSchedule, clearChecks bool) (restoreDrillSchedule, error) {
	row, err := sqlc.New().UpdateManagedPostgresRestoreDrillSchedule(ctx, s.catalog, sqlc.UpdateManagedPostgresRestoreDrillScheduleParams{
		SourceDatabaseID: databaseNullableUUID(schedule.sourceID), AccountID: databaseNullableUUID(schedule.account), OrgID: databaseNullableUUID(schedule.org),
		PolicySubjectID:  databaseNullableUUID(schedule.subject),
		ExpectedRevision: databaseNullableUUID(revision), NewRevision: databaseNullableUUID(schedule.id), EverySeconds: int32(schedule.everySeconds),
		NextDueAt: databaseNullableTime(schedule.nextDue), RevisionStartedAt: databaseNullableTime(schedule.revisionStartedAt), ClearChecks: clearChecks,
		CheckDefinitions: schedule.checkDefinitions,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return restoreDrillSchedule{}, ErrRestoreDrillScheduleRevisionChanged
	}
	return restoreDrillScheduleFromSQL(row), mapPostgresError(err)
}

func (s *PostgresStore) scheduledRestoreDrillSummary(ctx context.Context, source Database, revision string) (attempt, success *api.ManagedPostgresRestoreDrillRun, err error) {
	return readScheduledRestoreDrillSummary(ctx, s.catalog, source, revision)
}

// readCheckedScheduleEvidence uses the same revision and source fence as the CI gate.
func readCheckedScheduleEvidence(ctx context.Context, db sqlc.DBTX, source Database, schedule *restoreDrillSchedule) (restoreDrillSummaryEvidence, string, error) {
	var evidence restoreDrillSummaryEvidence
	if schedule == nil {
		return evidence, "", nil
	}
	checks, err := schedule.rowChecks()
	if err != nil || len(checks) == 0 {
		return evidence, "", err
	}
	attempt, success, err := readScheduledRestoreDrillSummary(ctx, db, source, schedule.id)
	if err != nil {
		return evidence, "", err
	}
	if !scheduledRestoreDrillVerdictsMatch(attempt, schedule.id, checks) || !scheduledRestoreDrillVerdictsMatch(success, schedule.id, checks) {
		return evidence, schedule.id, ErrConflict
	}
	evidence.attempt, evidence.success = attempt, success
	return evidence, schedule.id, nil
}

func readScheduledRestoreDrillSummary(ctx context.Context, db sqlc.DBTX, source Database, revision string) (attempt, success *api.ManagedPostgresRestoreDrillRun, err error) {
	rows, err := sqlc.New().ReadManagedPostgresScheduledRestoreDrillSummary(ctx, db, sqlc.ReadManagedPostgresScheduledRestoreDrillSummaryParams{
		SourceDatabaseID: databaseNullableUUID(source.ID), AccountID: databaseNullableUUID(source.AccountID),
		OrgID: databaseNullableUUID(source.OrgID), ScheduleRevision: databaseNullableUUID(revision),
	})
	if err != nil {
		return nil, nil, mapPostgresError(err)
	}
	for _, row := range rows {
		decoded, err := restoreDrillFromSQL(row.ManagedPostgresRestoreDrill)
		if err != nil {
			return nil, nil, err
		}
		if row.Kind == "attempt" {
			attempt = &decoded.ManagedPostgresRestoreDrillRun
		} else {
			success = &decoded.ManagedPostgresRestoreDrillRun
		}
	}
	return attempt, success, nil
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
		ExpectedLastRunID: databaseNullableUUID(schedule.lastRunID),
		NewRetryAt:        databaseNullableTime(retryAt), Code: code, NextAction: nextAction,
	})
	return mapPostgresError(err)
}

func (s *PostgresStore) insertScheduledRestoreDrill(ctx context.Context, r restoreDrillRun, limit int, schedule restoreDrillSchedule, nextDue time.Time) (bool, error) {
	return s.reserveScheduledRestoreDrill(ctx, r, limit, func(ctx context.Context, tx pgx.Tx) (int64, error) {
		return sqlc.New().AdvanceManagedPostgresRestoreDrillSchedule(ctx, tx, sqlc.AdvanceManagedPostgresRestoreDrillScheduleParams{
			SourceDatabaseID: databaseNullableUUID(schedule.sourceID), ScheduleID: databaseNullableUUID(schedule.id),
			ExpectedDueAt: databaseNullableTime(schedule.nextDue), ExpectedRetryAt: databaseNullableTime(schedule.retryAt),
			NewDueAt: databaseNullableTime(nextDue), LastRunID: databaseNullableUUID(r.RunID),
		})
	})
}

func (s *PostgresStore) insertRestoreDrillScheduleRunNow(ctx context.Context, r restoreDrillRun, limit int, schedule restoreDrillSchedule) (bool, error) {
	return s.reserveScheduledRestoreDrill(ctx, r, limit, func(ctx context.Context, tx pgx.Tx) (int64, error) {
		count, err := sqlc.New().RecordManagedPostgresRestoreDrillScheduleRunNow(ctx, tx, sqlc.RecordManagedPostgresRestoreDrillScheduleRunNowParams{
			SourceDatabaseID: databaseNullableUUID(schedule.sourceID), ScheduleID: databaseNullableUUID(schedule.id),
			AccountID: databaseNullableUUID(schedule.account), OrgID: databaseNullableUUID(schedule.org),
			RunID: databaseNullableUUID(r.RunID),
		})
		if err == nil && count == 0 {
			return 0, ErrRestoreDrillScheduleRevisionChanged
		}
		return count, err
	})
}

func (s *PostgresStore) reserveScheduledRestoreDrill(ctx context.Context, r restoreDrillRun, limit int, recordSlot func(context.Context, pgx.Tx) (int64, error)) (bool, error) {
	return s.reserveRestoreDrill(ctx, r, limit, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		q := sqlc.New()
		sourceID := databaseNullableUUID(r.SourceDatabaseID)
		// Follow the same source-before-schedule lock order as deletion.
		var ready int
		err := tx.QueryRow(ctx, "SELECT 1 FROM managed_postgres_databases WHERE id=$1 AND state='ready' FOR SHARE", sourceID).Scan(&ready)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, mapPostgresError(err)
		}
		// The occurrence pointer and run are committed together. Replays,
		// concurrent updates and quota failures leave the schedule untouched.
		count, err := recordSlot(ctx, tx)
		if err != nil || count == 0 {
			return false, mapPostgresError(err)
		}
		pending, err := q.ManagedPostgresSourceHasOutstandingRestoreDrill(ctx, tx, sourceID)
		if err != nil {
			return false, mapPostgresError(err)
		}
		if pending {
			return false, ErrRestoreDrillAlreadyPending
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
