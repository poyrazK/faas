package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ restoreDrillStore = (*PostgresStore)(nil)

func restoreDrillFromSQL(row sqlc.ManagedPostgresRestoreDrill) restoreDrillRun {
	out := restoreDrillRun{
		ManagedPostgresRestoreDrillRun: api.ManagedPostgresRestoreDrillRun{
			RunID: databaseUUID(row.RunID), SourceDatabaseID: databaseUUID(row.SourceDatabaseID),
			PointInTime: row.PointInTime.Time.UTC(), ExpectTable: row.ExpectTable,
			Status: row.Status, Step: row.Step, Code: row.Code,
			CreatedAt: row.CreatedAt.Time.UTC(), ExpiresAt: row.ExpiresAt.Time.UTC(),
		},
		account: databaseUUID(row.AccountID), org: databaseUUID(row.OrgID), policySubject: databaseUUID(row.PolicySubjectID),
		targetID: databaseUUID(row.TargetDatabaseID), leaseToken: databaseUUID(row.LeaseToken),
		backend: row.SourceBackendID, fingerprint: row.SourceBackendFingerprint, sourceResource: row.SourceResourceID,
	}
	if row.CheckedAt.Valid {
		at := row.CheckedAt.Time.UTC()
		elapsedMS := max(int64(0), at.Sub(out.CreatedAt).Milliseconds())
		out.CheckedAt, out.TimeToCheckMS = &at, &elapsedMS
	}
	if row.CleanedAt.Valid {
		at := row.CleanedAt.Time.UTC()
		out.CleanedAt = &at
	}
	return out
}

func (s *PostgresStore) insertRestoreDrill(ctx context.Context, r restoreDrillRun, limit int) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	tx, err := s.catalog.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, mapPostgresError(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Use the branch reservation owner lock so concurrent starts across
	// different sources share one allowance.
	if err := s.lockReservationOwner(ctx, tx, Database{AccountID: r.account, OrgID: r.org}); err != nil {
		return false, mapPostgresError(err)
	}
	q := sqlc.New()
	used, err := q.CountOutstandingManagedPostgresRestoreDrills(ctx, tx, databaseNullableUUID(r.policySubject))
	if err != nil {
		return false, mapPostgresError(err)
	}
	if used >= int64(limit) {
		// A retry may have raced the original insert and must still replay
		// even when that insert took the last place in the queue.
		_, err := q.ReadManagedPostgresRestoreDrill(ctx, tx, sqlc.ReadManagedPostgresRestoreDrillParams{
			SourceDatabaseID: databaseNullableUUID(r.SourceDatabaseID), RunID: databaseNullableUUID(r.RunID),
			AccountID: databaseNullableUUID(r.account), OrgID: databaseNullableUUID(r.org),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrRestoreDrillQueueFull
		}
		return false, mapPostgresError(err)
	}
	count, err := q.InsertManagedPostgresRestoreDrill(ctx, tx, sqlc.InsertManagedPostgresRestoreDrillParams{
		SourceDatabaseID: databaseNullableUUID(r.SourceDatabaseID), RunID: databaseNullableUUID(r.RunID),
		AccountID: databaseNullableUUID(r.account), OrgID: databaseNullableUUID(r.org),
		PolicySubjectID: databaseNullableUUID(r.policySubject), TargetDatabaseID: databaseNullableUUID(r.targetID),
		SourceBackendID: r.backend, SourceBackendFingerprint: r.fingerprint, SourceResourceID: r.sourceResource,
		PointInTime: databaseNullableTime(r.PointInTime), ExpectTable: r.ExpectTable,
	})
	if err != nil {
		return false, mapPostgresError(err)
	}
	return count == 1, mapPostgresError(tx.Commit(ctx))
}

func (s *PostgresStore) readRestoreDrillQueueUsed(ctx context.Context, subject string) (int64, error) {
	count, err := sqlc.New().CountOutstandingManagedPostgresRestoreDrills(ctx, s.catalog, databaseNullableUUID(subject))
	return count, mapPostgresError(err)
}

func (s *PostgresStore) getRestoreDrill(ctx context.Context, source Database, runID string) (restoreDrillRun, error) {
	id, err := postgresUUID(runID)
	if err != nil {
		return restoreDrillRun{}, ErrInvalid
	}
	row, err := sqlc.New().ReadManagedPostgresRestoreDrill(ctx, s.catalog, sqlc.ReadManagedPostgresRestoreDrillParams{
		SourceDatabaseID: databaseNullableUUID(source.ID), RunID: id,
		AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
	})
	return restoreDrillFromSQL(row), mapPostgresError(err)
}

func (s *PostgresStore) claimRestoreDrill(ctx context.Context) (restoreDrillRun, error) {
	row, err := sqlc.New().ClaimManagedPostgresRestoreDrill(ctx, s.catalog, databaseNullableUUID(uuid.NewString()))
	return restoreDrillFromSQL(row), mapPostgresError(err)
}

func (s *PostgresStore) saveRestoreDrill(ctx context.Context, r restoreDrillRun, deferred bool) error {
	if r.leaseToken == "" {
		return ErrConflict
	}
	var checked, cleaned time.Time
	if r.CheckedAt != nil {
		checked = *r.CheckedAt
	}
	if r.CleanedAt != nil {
		cleaned = *r.CleanedAt
	}
	count, err := sqlc.New().SaveManagedPostgresRestoreDrill(ctx, s.catalog, sqlc.SaveManagedPostgresRestoreDrillParams{
		SourceDatabaseID: databaseNullableUUID(r.SourceDatabaseID), RunID: databaseNullableUUID(r.RunID),
		LeaseToken: databaseNullableUUID(r.leaseToken), Status: r.Status, Step: r.Step, Code: r.Code,
		CheckedAt: databaseNullableTime(checked), CleanedAt: databaseNullableTime(cleaned), Deferred: deferred,
	})
	if err == nil && count != 1 {
		return ErrConflict
	}
	return mapPostgresError(err)
}

func (s *PostgresStore) listRestoreDrills(ctx context.Context, source Database, limit int, cursor string) (api.ManagedPostgresRestoreDrillList, error) {
	page := api.ManagedPostgresRestoreDrillList{SourceDatabaseID: source.ID, Items: make([]api.ManagedPostgresRestoreDrillRun, 0, limit)}
	args := sqlc.ListManagedPostgresRestoreDrillsParams{
		SourceDatabaseID: databaseNullableUUID(source.ID), AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
		RowLimit: int32(limit + 1),
	}
	if cursor != "" {
		anchor, err := s.getRestoreDrill(ctx, source, cursor)
		if err != nil {
			return page, err
		}
		args.BeforeAt, args.BeforeRunID = databaseNullableTime(anchor.CreatedAt), databaseNullableUUID(anchor.RunID)
	}
	rows, err := sqlc.New().ListManagedPostgresRestoreDrills(ctx, s.catalog, args)
	if err != nil {
		return page, mapPostgresError(err)
	}
	for _, row := range rows[:min(len(rows), limit)] {
		run := restoreDrillFromSQL(row.ManagedPostgresRestoreDrill).ManagedPostgresRestoreDrillRun
		current := row.MatchesCurrentSource
		run.MatchesCurrentSource = &current
		page.Items = append(page.Items, run)
	}
	if len(rows) > limit {
		page.NextCursor = page.Items[len(page.Items)-1].RunID
	}
	return page, nil
}

func (s *PostgresStore) restoreDrillSummary(ctx context.Context, source Database) (attempt, success *api.ManagedPostgresRestoreDrillRun, err error) {
	rows, err := sqlc.New().ReadManagedPostgresRestoreDrillSummary(ctx, s.catalog, sqlc.ReadManagedPostgresRestoreDrillSummaryParams{
		SourceDatabaseID: databaseNullableUUID(source.ID), AccountID: databaseNullableUUID(source.AccountID), OrgID: databaseNullableUUID(source.OrgID),
	})
	if err != nil {
		return nil, nil, mapPostgresError(err)
	}
	for _, row := range rows {
		run := restoreDrillFromSQL(row.ManagedPostgresRestoreDrill).ManagedPostgresRestoreDrillRun
		if row.Kind == "attempt" {
			attempt = &run
		} else {
			success = &run
		}
	}
	return attempt, success, nil
}
