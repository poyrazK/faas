package managedpostgres

import (
	"context"
	"errors"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ recoveryReportStore = (*PostgresStore)(nil)

func (s *PostgresStore) readRecoveryReportEvidence(ctx context.Context, accountID, databaseID string) ([]recoveryReportEvidence, error) {
	return retryPostgresRecoverySnapshot(func() ([]recoveryReportEvidence, error) {
		return s.readRecoveryReportSnapshot(ctx, accountID, databaseID)
	})
}

func retryPostgresRecoverySnapshot[T any](read func() (T, error)) (T, error) {
	for attempt := 0; ; attempt++ {
		result, err := read()
		// Authentication can update a key's last-used timestamp while the
		// transaction is locking the grant. A fresh snapshot reapplies the fence.
		var pgErr *pgconn.PgError
		if attempt >= 2 || !errors.As(err, &pgErr) || pgErr.Code != pgerrcode.SerializationFailure {
			return result, mapPostgresError(err)
		}
	}
}

func (s *PostgresStore) readRecoveryReportSnapshot(ctx context.Context, accountID, databaseID string) ([]recoveryReportEvidence, error) {
	var report []recoveryReportEvidence
	// Keep the inventory, data identities and drill evidence in one snapshot.
	// The intent pool applies the same organization access fence as inventory reads.
	err := pgx.BeginTxFunc(ctx, s.catalog, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		databases, err := recoveryReportDatabases(ctx, tx, accountID, databaseID)
		if err != nil {
			return err
		}
		ids := make([]pgtype.UUID, 0, len(databases))
		for _, source := range databases {
			if databaseID != "" || source.EnvironmentCloneOperationID == "" {
				ids = append(ids, databaseNullableUUID(source.ID))
				report = append(report, recoveryReportEvidence{source: source})
			}
		}
		if len(ids) == 0 {
			return nil
		}
		evidence, err := readRestoreDrillSummaries(ctx, tx, sqlc.ReadManagedPostgresRestoreDrillSummariesParams{SourceDatabaseIds: ids})
		if err != nil {
			return err
		}
		rows, err := sqlc.New().ListManagedPostgresRecoveryDrillSchedules(ctx, tx, ids)
		if err != nil {
			return err
		}
		schedules := make(map[string]*restoreDrillSchedule, len(rows))
		for _, row := range rows {
			schedule := restoreDrillScheduleFromSQL(row.ManagedPostgresRestoreDrillSchedule)
			schedules[schedule.sourceID] = &schedule
		}
		alerts, err := readRecoveryAlertViews(ctx, tx, ids, nil)
		if err != nil {
			return err
		}
		var backups map[string]*api.ManagedPostgresRecoveryBackup
		if ctx.Value(portableBackupEvidenceKey{}) == true {
			backups, err = readRecoveryBackupEvidence(ctx, tx, ids)
			if err != nil {
				return err
			}
		}
		for i := range report {
			id := report[i].source.ID
			report[i].restoreDrillSummaryEvidence = evidence[id]
			report[i].schedule = schedules[id]
			view := alerts[id]
			report[i].alerts = view.ManagedPostgresRecoveryAlerts
			report[i].policyEnabledAt = view.enabledAt
			report[i].backup = backups[id]
			if view.Policy != nil && view.Policy.RequiresScheduledChecks() {
				report[i].scheduled, report[i].scheduleRevision, report[i].scheduledErr =
					readCheckedScheduleEvidence(ctx, tx, report[i].source, schedules[id])
				if err := report[i].scheduledErr; err != nil && !errors.Is(err, ErrConflict) {
					return err
				}
			}
		}
		return nil
	})
	return report, err
}

func recoveryReportDatabases(ctx context.Context, tx pgx.Tx, accountID, databaseID string) ([]Database, error) {
	if databaseID == "" {
		return listPostgresCustomerDatabases(ctx, tx, accountID)
	}
	db, err := getPostgresCustomerDatabase(ctx, tx, accountID, databaseID)
	if err != nil {
		return nil, err
	}
	if db.State == StateDeleted {
		return nil, ErrNotFound
	}
	return []Database{db}, nil
}
