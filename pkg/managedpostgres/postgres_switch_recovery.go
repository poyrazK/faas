package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PostgresStore) recoverySlotHeld(ctx context.Context, subject string) (bool, error) {
	params := sqlc.ManagedPostgresRestoreSlotHeldParams{AccountID: databaseNullableUUID(subject)}
	if subject == Organization(ctx) {
		params.OrgID = params.AccountID
	}
	return sqlc.New().ManagedPostgresRestoreSlotHeld(ctx, s.catalog, params)
}

// Uses the switch transaction and the regular owner lock. The target is
// counted immediately, so competing creates, restores and rollback requests
// all see the same usage. No expiring restore slot is granted.
func (s *PostgresStore) reserveRecovery(ctx context.Context, tx pgx.Tx, r switchRecovery, source, target Database, limit int) error {
	if tx == nil {
		return ErrUnsupported
	}
	if err := s.lockReservationOwner(ctx, tx, source); err != nil {
		return mapPostgresError(err)
	}
	q := sqlc.New()
	account := databaseNullableUUID(source.AccountID)
	lock := func(id string) (Database, error) {
		row, err := q.LockManagedPostgresLifecycleDatabase(ctx, tx, sqlc.LockManagedPostgresLifecycleDatabaseParams{AccountID: account, ID: databaseNullableUUID(id)})
		if err != nil {
			return Database{}, mapPostgresError(err)
		}
		if row.CutoverID.Valid {
			return Database{}, ErrConflict
		}
		return databaseFromSQL(row), nil
	}
	current, err := lock(r.SourceID)
	if err != nil {
		return err
	}
	if !r.sourceMatches(current) || current.OrgID != source.OrgID || current.AccountID != source.AccountID {
		return ErrConflict
	}
	if r.Mode == "reuse" {
		d, err := lock(target.ID)
		if err != nil {
			return err
		}
		if !r.targetMatches(d) || d.OrgID != source.OrgID || d.Name != target.Name {
			return ErrConflict
		}
		count, err := q.CountManagedPostgresCutoverTargetBindings(ctx, tx, target.ID)
		if err != nil {
			return mapPostgresError(err)
		}
		if count != 0 {
			return ErrConflict
		}
	} else {
		used, err := s.countReservationOwner(ctx, tx, target)
		if err != nil {
			return mapPostgresError(err)
		}
		// The same single extra place is available to an ordinary temporary
		// restore OR a coordinated replacement, never both.
		if err := r.capacity(used, limit, false); err != nil {
			return err
		}
		if r.Mode == "replacement" {
			allowed, err := s.reservationTakesRestoreSlot(ctx, tx, target, used, limit)
			if err != nil {
				return err
			}
			if !allowed {
				return ErrQuotaExceeded
			}
		}
		if _, err = q.InsertManagedPostgresLifecycleDatabase(ctx, tx, lifecycleInsertParams(target, account, databaseNullableUUID(target.ID))); err != nil {
			return mapPostgresError(err)
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO release_database_switch_recoveries
 (switch_id,subject_id,source_id,source_provider_id,source_resource_id,target_id,target_resource_id,restore_point,plan_hash,capacity_mode,grace_seconds)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, r.ID, r.Subject, r.SourceID, r.ProviderID, r.ResourceID, r.TargetID, r.TargetResourceID, r.Point, r.Hash, r.Mode, r.Grace)
	return mapPostgresError(err)
}

func (s *PostgresStore) switchRecovery(ctx context.Context, id string) (switchRecovery, error) {
	return readSwitchRecovery(ctx, s.catalog, id)
}
func readSwitchRecovery(ctx context.Context, conn sqlc.DBTX, id string) (switchRecovery, error) {
	var r switchRecovery
	var activated, released *time.Time
	err := conn.QueryRow(ctx, `SELECT switch_id::text,subject_id::text,source_id::text,source_provider_id,source_resource_id,
 target_id::text,target_resource_id,restore_point,plan_hash,capacity_mode,grace_seconds,activated_at,released_at
 FROM release_database_switch_recoveries WHERE switch_id=$1`, id).Scan(&r.ID, &r.Subject, &r.SourceID, &r.ProviderID, &r.ResourceID,
		&r.TargetID, &r.TargetResourceID, &r.Point, &r.Hash, &r.Mode, &r.Grace, &activated, &released)
	if activated != nil {
		r.Activated = *activated
	}
	if released != nil {
		r.Released = *released
	}
	return r, mapPostgresError(err)
}

func (s *PostgresStore) releaseRecovery(ctx context.Context, id string, now time.Time) error {
	tag, err := s.catalog.Exec(ctx, `UPDATE release_database_switch_recoveries SET released_at=coalesce(released_at,$2)
 WHERE switch_id=$1 AND activated_at IS NULL`, id, now)
	if err != nil {
		return mapPostgresError(err)
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

func (s *PostgresStore) checkRecoveryTarget(ctx context.Context, target string) error {
	return checkRecoveryTarget(ctx, s.catalog, target, "")
}

func checkRecoveryTarget(ctx context.Context, conn sqlc.DBTX, target, switchID string) error {
	var reserved string
	err := conn.QueryRow(ctx, `SELECT switch_id::text FROM release_database_switch_recoveries
 WHERE target_id=$1 AND activated_at IS NULL AND released_at IS NULL`, target).Scan(&reserved)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return mapPostgresError(err)
	}
	if reserved != switchID {
		return ErrConflict
	}
	return nil
}

func activateRecovery(ctx context.Context, tx pgx.Tx, c Cutover, rows []sqlc.ManagedPostgresDatabase, now time.Time) error {
	r, err := readSwitchRecovery(ctx, tx, c.ID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !r.pending() || r.SourceID != c.Source.ID || r.TargetID != c.Target.ID {
		return activationBlocked(ActivationDatabasesChanged)
	}
	for _, row := range rows {
		d := databaseFromSQL(row)
		if !r.sourceMatches(d) && !r.targetMatches(d) {
			return activationBlocked(ActivationDatabasesChanged)
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE release_database_switch_recoveries SET activated_at=$2
 WHERE switch_id=$1 AND activated_at IS NULL AND released_at IS NULL`, c.ID, now)
	if err != nil {
		return mapPostgresError(err)
	}
	if tag.RowsAffected() != 1 {
		return activationBlocked(ActivationDatabasesChanged)
	}
	return nil
}
