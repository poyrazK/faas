package managedpostgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	capacitySQL "github.com/onebox-faas/faas/pkg/connectioncapacity/sqlc"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const postgresBindingColumns = `id::text, account_id::text, database_id::text,
app_id::text, scope, environment_key, access, provider_identity_id,
credential_ref, credential_generation, rotation_previous_generation,
rotation_wake_id::text, rotation_cleanup_ready, state, last_error_code, lease_token,
lease_until, attempt_count, retry_at, created_at, updated_at, deleted_at, connection_limit, database_account_id::text`

var _ BindingStore = (*PostgresStore)(nil)

func (s *PostgresStore) ReserveBinding(ctx context.Context, binding Binding) (Binding, bool, error) {
	if err := validateBindingReservation(binding); err != nil {
		return Binding{}, false, err
	}
	id, err := postgresUUID(binding.ID)
	if err != nil {
		return Binding{}, false, err
	}
	accountID, err := postgresUUID(binding.AccountID)
	if err != nil {
		return Binding{}, false, err
	}
	databaseID, err := postgresUUID(binding.DatabaseID)
	if err != nil {
		return Binding{}, false, err
	}
	appID, err := postgresUUID(binding.AppID)
	if err != nil {
		return Binding{}, false, err
	}
	if binding.RetryAt.IsZero() {
		binding.RetryAt = binding.CreatedAt
	}

	tx, err := s.catalog.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Binding{}, false, fmt.Errorf("managed postgres: begin binding reservation: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// This lock is shared with customer app-secret mutations. It turns the
	// cross-table "binding or customer secret, never both" rule into one
	// serial decision even when multiple apid replicas race.
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(managed_secret_target_lock_key($1, $2, $3))`,
		appID, binding.Scope, binding.EnvironmentKey,
	); err != nil {
		return Binding{}, false, mapPostgresError(err)
	}

	appOwner, err := sqlc.New().LockManagedPostgresBindingAppOwner(ctx, tx, sqlc.LockManagedPostgresBindingAppOwnerParams{AppID: appID, DatabaseID: databaseID})
	if err != nil {
		return Binding{}, false, mapPostgresError(err)
	}
	if databaseUUID(appOwner) != binding.AccountID {
		return Binding{}, false, ErrNotFound
	}
	databaseNamespace, err := postgresUUID(binding.DatabaseNamespace())
	if err != nil {
		return Binding{}, false, err
	}
	// Lock the admitted mirror exclusively before taking the lifecycle key-share
	// lock below. This avoids concurrent key-share upgrades in capacity admission.
	if err := capacitySQL.New().CapacityLockBindingTarget(ctx, tx, capacitySQL.CapacityLockBindingTargetParams{AccountID: binding.DatabaseNamespace(), DatabaseID: binding.DatabaseID}); err != nil {
		return Binding{}, false, mapPostgresError(err)
	}
	if binding.rehearsalCopy != nil {
		if err := lockAppRehearsalBindingTarget(ctx, tx, binding); err != nil {
			return Binding{}, false, err
		}
	} else if _, err := sqlc.New().LockManagedPostgresCustomerDatabase(ctx, tx, sqlc.LockManagedPostgresCustomerDatabaseParams{AccountID: databaseNamespace, ID: databaseID}); err != nil {
		return Binding{}, false, mapPostgresError(err)
	}
	database, err := sqlc.New().ReadManagedPostgresLifecycleRestoreSource(ctx, tx, databaseID)
	if err != nil {
		return Binding{}, false, mapPostgresError(err)
	}
	if database.State != "ready" && database.State != "provisioning" {
		return Binding{}, false, ErrConflict
	}
	if err := checkRecoveryTarget(ctx, tx, binding.DatabaseID, ""); err != nil {
		return Binding{}, false, err
	}
	if binding.Access == CredentialReplicaOnly && database.ServiceClass != string(ClassProduction) {
		return Binding{}, false, ErrUnsupported
	}
	if err := customRoleBindingFence(ctx, tx, binding, databaseID); err != nil {
		return Binding{}, false, err
	}

	existing, err := queryBinding(ctx, tx,
		`SELECT `+postgresBindingColumns+` FROM managed_postgres_bindings WHERE id = $1`,
		id,
	)
	if err == nil {
		if !sameBindingReservation(existing, binding) {
			return Binding{}, false, ErrConflict
		}
		if err := tx.Commit(ctx); err != nil {
			return Binding{}, false, mapPostgresError(err)
		}
		return existing, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Binding{}, false, err
	}

	existing, err = queryBinding(ctx, tx,
		`SELECT `+postgresBindingColumns+` FROM managed_postgres_bindings
		 WHERE app_id = $1 AND scope = $2 AND environment_key = $3 AND state <> 'deleted'`,
		appID, binding.Scope, binding.EnvironmentKey,
	)
	if err == nil {
		if existing.DatabaseID != binding.DatabaseID || existing.Access != binding.Access {
			return Binding{}, false, ErrConflict
		}
		if err := tx.Commit(ctx); err != nil {
			return Binding{}, false, mapPostgresError(err)
		}
		return existing, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Binding{}, false, err
	}

	var secretExists bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM app_secrets
			WHERE app_id = $1 AND scope = $2 AND key = $3
		)`,
		appID, binding.Scope, binding.EnvironmentKey,
	).Scan(&secretExists); err != nil {
		return Binding{}, false, mapPostgresError(err)
	}
	if secretExists {
		return Binding{}, false, ErrConflict
	}
	if binding.appBindingLimit > 0 {
		// Serialize every new binding of the app so concurrent reservations
		// for different targets cannot each pass the count.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('managed_postgres_app_bindings:' || $1::text, 0))`, appID); err != nil {
			return Binding{}, false, mapPostgresError(err)
		}
		var count int
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM managed_postgres_bindings WHERE app_id = $1 AND state <> 'deleted'`,
			appID,
		).Scan(&count); err != nil {
			return Binding{}, false, mapPostgresError(err)
		}
		if count >= binding.appBindingLimit {
			return Binding{}, false, &BindingLimitError{Limit: binding.appBindingLimit, Observed: count}
		}
	}

	created, err := queryBinding(ctx, tx,
		`INSERT INTO managed_postgres_bindings (
			id, account_id, database_id, app_id, scope, environment_key, access,
			credential_generation, state, retry_at, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING `+postgresBindingColumns,
		id, accountID, databaseID, appID, binding.Scope, binding.EnvironmentKey,
		string(binding.Access), binding.CredentialGeneration, string(binding.State),
		binding.RetryAt, binding.CreatedAt, binding.UpdatedAt,
	)
	if err != nil {
		return Binding{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Binding{}, false, mapPostgresError(err)
	}
	return created, true, nil
}

func (s *PostgresStore) GetBinding(ctx context.Context, accountID, bindingID string) (Binding, error) {
	account, err := postgresUUID(accountID)
	if err != nil {
		return Binding{}, err
	}
	id, err := postgresUUID(bindingID)
	if err != nil {
		return Binding{}, err
	}
	return queryBinding(ctx, s.catalog,
		`SELECT `+postgresBindingColumns+` FROM managed_postgres_bindings
		 WHERE account_id = $1 AND id = $2`,
		account, id,
	)
}

// lockAppRehearsalBindingTarget applies the private reservation guard under
// the same transaction as the public binding's secret and capacity fences.
func lockAppRehearsalBindingTarget(ctx context.Context, tx pgx.Tx, binding Binding) error {
	copy := binding.rehearsalCopy
	if !copy.valid() || !copy.ownsBinding(binding) {
		return ErrConflict
	}
	var id pgtype.UUID
	err := tx.QueryRow(ctx, `
		SELECT d.id FROM managed_postgres_databases d JOIN apps a ON a.id=d.id
		WHERE d.id=$1 AND d.account_id=$2 AND a.account_id=$2 AND a.org_id=d.org_id
		  AND d.restore_source_database_id=$3 AND d.restore_point_in_time=$4
		  AND d.name=$5 AND d.state='ready' AND d.expires_at>statement_timestamp()
		  AND a.visibility='internal' AND a.public_auth_mode='internal_only'
		  AND a.status='active' AND a.preview_pr_state='open' AND a.preview_expires_at>statement_timestamp()
		  AND a.preview_of_slug LIKE 'api-sandbox:%' AND a.manifest->>'api_sandbox_run'='true'
		  AND a.manifest #>> '{api_sandbox_replay,postgres_rehearsal,database_hash}'=$6
		  AND a.manifest #>> '{api_sandbox_replay,postgres_rehearsal,request,source_database_id}'=$3::text
		  AND a.manifest #>> '{api_sandbox_replay,postgres_rehearsal,request,environment_key}'=$7
		FOR KEY SHARE OF d FOR SHARE OF a`,
		copy.AppID, copy.AccountID, copy.SourceID, copy.PointInTime, restoreDrillCopyName(copy.AppID), copy.SourceHash, copy.EnvironmentKey,
	).Scan(&id)
	return mapPostgresError(err)
}

func (s *PostgresStore) ListBindings(ctx context.Context, accountID, databaseID string) ([]Binding, error) {
	account, err := postgresUUID(accountID)
	if err != nil {
		return nil, err
	}
	database, err := postgresUUID(databaseID)
	if err != nil {
		return nil, err
	}
	rows, err := s.catalog.Query(ctx,
		`SELECT `+postgresBindingColumns+` FROM managed_postgres_bindings
		 WHERE database_account_id = $1 AND database_id = $2 AND state <> 'deleted'
		 ORDER BY created_at, id`,
		account, database,
	)
	if err != nil {
		return nil, mapPostgresError(err)
	}
	defer rows.Close()
	items := make([]Binding, 0)
	for rows.Next() {
		binding, scanErr := scanBinding(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, binding)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPostgresError(err)
	}
	return items, nil
}

func (s *PostgresStore) DueBindings(ctx context.Context, includeProvisioning bool, limit int, now time.Time) ([]Binding, error) {
	if limit < 1 || limit > 100 || now.IsZero() {
		return nil, ErrInvalid
	}
	rows, err := new(sqlc.Queries).ManagedPostgresDueBindings(ctx, s.catalog, sqlc.ManagedPostgresDueBindingsParams{
		IncludeProvisioning: includeProvisioning, ObservedAt: pgtype.Timestamptz{Time: now, Valid: true}, BatchLimit: int32(limit)})
	if err != nil {
		return nil, mapPostgresError(err)
	}
	items := make([]Binding, 0, len(rows))
	for _, row := range rows {
		items = append(items, bindingFromSQL(row))
	}
	return items, nil
}

func bindingFromSQL(row sqlc.ManagedPostgresBinding) Binding {
	binding := Binding{ID: databaseUUID(row.ID), AccountID: databaseUUID(row.AccountID), DatabaseAccountID: databaseUUID(row.DatabaseAccountID), DatabaseID: databaseUUID(row.DatabaseID), AppID: databaseUUID(row.AppID), ConnectionLimit: row.ConnectionLimit,
		Scope: row.Scope, EnvironmentKey: row.EnvironmentKey, Access: CredentialAccess(row.Access), ProviderIdentityID: row.ProviderIdentityID.String,
		CredentialRef: row.CredentialRef.String, CredentialGeneration: row.CredentialGeneration, RotationPreviousGeneration: row.RotationPreviousGeneration.Int64,
		RotationWakeID: databaseUUID(row.RotationWakeID), RotationCleanupReady: row.RotationCleanupReady, State: BindingState(row.State),
		LastErrorCode: row.LastErrorCode.String, LeaseToken: row.LeaseToken.String, LeaseUntil: row.LeaseUntil.Time, AttemptCount: row.AttemptCount,
		RetryAt: row.RetryAt.Time, CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time}
	if row.DeletedAt.Valid {
		at := row.DeletedAt.Time
		binding.DeletedAt = &at
	}
	return binding
}

func (s *PostgresStore) BeginBindingRotation(ctx context.Context, accountID, bindingID, wakeID string, now time.Time) (Binding, bool, error) {
	if wakeID == "" || now.IsZero() {
		return Binding{}, false, ErrInvalid
	}
	account, err := postgresUUID(accountID)
	if err != nil {
		return Binding{}, false, err
	}
	id, err := postgresUUID(bindingID)
	if err != nil {
		return Binding{}, false, err
	}
	wake, err := postgresUUID(wakeID)
	if err != nil {
		return Binding{}, false, err
	}
	binding, err := queryBinding(ctx, s.catalog,
		`UPDATE managed_postgres_bindings SET
			credential_generation = credential_generation + 1,
			rotation_previous_generation = credential_generation,
			rotation_wake_id = $1, rotation_cleanup_ready = false,
			state = 'provisioning', last_error_code = NULL,
			lease_token = NULL, lease_until = NULL, attempt_count = 0,
			retry_at = $2, updated_at = $2
		 WHERE account_id = $3 AND id = $4 AND state = 'ready'
		   AND rotation_previous_generation IS NULL
		   AND credential_generation < 9223372036854775807
		 RETURNING `+postgresBindingColumns,
		wake, now, account, id,
	)
	if err == nil {
		return binding, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Binding{}, false, err
	}
	existing, getErr := queryBinding(ctx, s.catalog,
		`SELECT `+postgresBindingColumns+` FROM managed_postgres_bindings WHERE account_id = $1 AND id = $2`,
		account, id,
	)
	if getErr != nil {
		return Binding{}, false, getErr
	}
	if existing.RotationPreviousGeneration > 0 && existing.RotationWakeID != "" {
		return existing, false, nil
	}
	return Binding{}, false, ErrConflict
}

func (s *PostgresStore) ClaimBinding(ctx context.Context, accountID, bindingID, leaseToken string, operation BindingState, now, leaseUntil time.Time) (Binding, error) {
	if leaseToken == "" || now.IsZero() || !leaseUntil.After(now) ||
		(operation != BindingStateProvisioning && operation != BindingStateDeleting && operation != BindingStateRetiring) {
		return Binding{}, ErrInvalid
	}
	account, err := postgresUUID(accountID)
	if err != nil {
		return Binding{}, err
	}
	id, err := postgresUUID(bindingID)
	if err != nil {
		return Binding{}, err
	}
	if operation == BindingStateRetiring {
		row, claimErr := sqlc.New().ClaimManagedPostgresBindingRetirement(ctx, s.catalog, sqlc.ClaimManagedPostgresBindingRetirementParams{LeaseToken: leaseToken, LeaseUntil: pgtype.Timestamptz{Time: leaseUntil, Valid: true}, Now: pgtype.Timestamptz{Time: now, Valid: true}, AccountID: account, ID: id})
		if errors.Is(claimErr, pgx.ErrNoRows) {
			if _, lookupErr := s.GetBinding(ctx, accountID, bindingID); lookupErr != nil {
				return Binding{}, lookupErr
			}
			return Binding{}, ErrConflict
		}
		if claimErr != nil {
			return Binding{}, mapPostgresError(claimErr)
		}
		return bindingFromDeliveryRow(sqlc.FinishManagedPostgresBindingProvisionRow(row)), nil
	}
	binding, err := queryBinding(ctx, s.catalog,
		`UPDATE managed_postgres_bindings SET
			state = $1, lease_token = $2, lease_until = $3, updated_at = $4,
			attempt_count = CASE WHEN $1 IN ('deleting','retiring') AND state <> $1
				THEN 1 ELSE least(attempt_count + 1, 30) END,
			last_error_code = CASE WHEN state <> $1 THEN NULL ELSE last_error_code END,
			retry_at = $4
		 WHERE account_id = $5 AND id = $6 AND state <> 'deleted'
		   AND (lease_until IS NULL OR lease_until <= $4)
		   AND (($1 = 'provisioning' AND state IN ('provisioning','failed') AND retry_at <= $4)
		     OR ($1 = 'deleting')
		     OR ($1 = 'retiring' AND state IN ('ready','retiring') AND rotation_cleanup_ready
		         AND rotation_previous_generation IS NOT NULL AND retry_at <= $4))
		 RETURNING `+postgresBindingColumns,
		string(operation), leaseToken, leaseUntil, now, account, id,
	)
	if !errors.Is(err, ErrNotFound) {
		return binding, err
	}
	var exists bool
	if existsErr := s.catalog.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM managed_postgres_bindings WHERE account_id = $1 AND id = $2)`,
		account, id,
	).Scan(&exists); existsErr != nil {
		return Binding{}, mapPostgresError(existsErr)
	}
	if !exists {
		return Binding{}, ErrNotFound
	}
	return Binding{}, ErrConflict
}

func (s *PostgresStore) FinishBindingProvision(ctx context.Context, bindingID, leaseToken, providerIdentityID, credentialRef string, now time.Time) (Binding, error) {
	if leaseToken == "" || !validOpaqueID(providerIdentityID) || !validOpaqueID(credentialRef) || now.IsZero() {
		return Binding{}, ErrInvalid
	}
	id, err := postgresUUID(bindingID)
	if err != nil {
		return Binding{}, err
	}
	tx, err := s.catalog.Begin(ctx)
	if err != nil {
		return Binding{}, mapPostgresError(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	if err := q.LockManagedPostgresRotationApp(ctx, tx, id); err != nil {
		return Binding{}, mapPostgresError(err)
	}
	row, err := q.FinishManagedPostgresBindingProvision(ctx, tx, sqlc.FinishManagedPostgresBindingProvisionParams{ProviderIdentityID: providerIdentityID, CredentialRef: credentialRef, Now: pgtype.Timestamptz{Time: now, Valid: true}, ID: id, LeaseToken: leaseToken})
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, ErrConflict
	}
	if err != nil {
		return Binding{}, mapPostgresError(err)
	}
	binding, err := ensurePostgresRotationRefresh(ctx, tx, bindingFromDeliveryRow(row))
	if err != nil {
		return Binding{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Binding{}, mapPostgresError(err)
	}
	return binding, nil
}

func (s *PostgresStore) ReleaseBinding(ctx context.Context, bindingID, leaseToken string, next BindingState, errorCode string, now, retryAt time.Time) error {
	if leaseToken == "" || now.IsZero() || retryAt.Before(now) || !validErrorCode(errorCode) ||
		(next != BindingStateProvisioning && next != BindingStateDeleting && next != BindingStateRetiring && next != BindingStateFailed) {
		return ErrInvalid
	}
	id, err := postgresUUID(bindingID)
	if err != nil {
		return err
	}
	command, err := s.catalog.Exec(ctx,
		// A failed release start may have marked the binding for deletion while
		// this lease was held; that stands and is due now.
		`UPDATE managed_postgres_bindings SET state = CASE WHEN state = 'deleting' THEN state ELSE $1 END,
			last_error_code = NULLIF($2, ''), lease_token = NULL, lease_until = NULL,
			retry_at = CASE WHEN state = 'deleting' AND $1 <> 'deleting' THEN $4 ELSE $3 END, updated_at = $4
		 WHERE id = $5 AND lease_token = $6 AND lease_until > $4`,
		string(next), errorCode, retryAt, now, id, leaseToken,
	)
	if err != nil {
		return mapPostgresError(err)
	}
	if command.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

func (s *PostgresStore) FinishBindingRotationCleanup(ctx context.Context, bindingID, leaseToken, wakeID string, now time.Time) (Binding, error) {
	if leaseToken == "" || wakeID == "" || now.IsZero() {
		return Binding{}, ErrInvalid
	}
	id, err := postgresUUID(bindingID)
	if err != nil {
		return Binding{}, err
	}
	wake, err := postgresUUID(wakeID)
	if err != nil {
		return Binding{}, err
	}
	binding, err := queryBinding(ctx, s.catalog,
		`UPDATE managed_postgres_bindings SET state = 'ready',
			rotation_previous_generation = NULL, rotation_wake_id = NULL,
			rotation_cleanup_ready = false, last_error_code = NULL,
			lease_token = NULL, lease_until = NULL, attempt_count = 0,
			retry_at = $1, updated_at = $1
		 WHERE id = $2 AND state = 'retiring' AND lease_token = $3 AND lease_until > $1
		   AND rotation_wake_id = $4 AND rotation_cleanup_ready
		   AND rotation_previous_generation IS NOT NULL
		 RETURNING `+postgresBindingColumns,
		now, id, leaseToken, wake,
	)
	if errors.Is(err, ErrNotFound) {
		return Binding{}, ErrConflict
	}
	return binding, err
}

func (s *PostgresStore) FinishBindingDelete(ctx context.Context, bindingID, leaseToken string, now time.Time) (Binding, error) {
	if leaseToken == "" || now.IsZero() {
		return Binding{}, ErrInvalid
	}
	id, err := postgresUUID(bindingID)
	if err != nil {
		return Binding{}, err
	}
	binding, err := queryBinding(ctx, s.catalog,
		`UPDATE managed_postgres_bindings AS binding SET state = 'deleted',
			last_error_code = NULL, lease_token = NULL, lease_until = NULL,
			rotation_previous_generation = NULL, rotation_wake_id = NULL, rotation_cleanup_ready = false,
			attempt_count = 0, retry_at = $1, updated_at = $1, deleted_at = $1
		 WHERE binding.id = $2 AND binding.state = 'deleting' AND binding.lease_token = $3
		   AND binding.lease_until > $1
		   AND NOT EXISTS (
			SELECT 1 FROM app_secrets secret
			WHERE secret.managed_postgres_binding_id = binding.id
		   )
		 RETURNING `+postgresBindingColumns,
		now, id, leaseToken,
	)
	if errors.Is(err, ErrNotFound) {
		return Binding{}, ErrConflict
	}
	return binding, err
}

type bindingScanner interface {
	Scan(...any) error
}

func queryBinding(ctx context.Context, queryer databaseQueryer, query string, arguments ...any) (Binding, error) {
	return scanBinding(queryer.QueryRow(ctx, query, arguments...))
}

func scanBinding(row bindingScanner) (Binding, error) {
	var binding Binding
	var providerIdentityID, credentialRef, lastErrorCode, leaseToken pgtype.Text
	var rotationPreviousGeneration pgtype.Int8
	var rotationWakeID pgtype.Text
	var leaseUntil, deletedAt pgtype.Timestamptz
	if err := row.Scan(
		&binding.ID, &binding.AccountID, &binding.DatabaseID, &binding.AppID,
		&binding.Scope, &binding.EnvironmentKey, &binding.Access,
		&providerIdentityID, &credentialRef, &binding.CredentialGeneration,
		&rotationPreviousGeneration, &rotationWakeID, &binding.RotationCleanupReady,
		&binding.State, &lastErrorCode, &leaseToken, &leaseUntil,
		&binding.AttemptCount, &binding.RetryAt, &binding.CreatedAt,
		&binding.UpdatedAt, &deletedAt, &binding.ConnectionLimit, &binding.DatabaseAccountID,
	); err != nil {
		return Binding{}, mapPostgresError(err)
	}
	if providerIdentityID.Valid {
		binding.ProviderIdentityID = providerIdentityID.String
	}
	if credentialRef.Valid {
		binding.CredentialRef = credentialRef.String
	}
	if rotationPreviousGeneration.Valid {
		binding.RotationPreviousGeneration = rotationPreviousGeneration.Int64
	}
	if rotationWakeID.Valid {
		binding.RotationWakeID = rotationWakeID.String
	}
	if lastErrorCode.Valid {
		binding.LastErrorCode = lastErrorCode.String
	}
	if leaseToken.Valid {
		binding.LeaseToken = leaseToken.String
	}
	if leaseUntil.Valid {
		binding.LeaseUntil = leaseUntil.Time
	}
	if deletedAt.Valid {
		binding.DeletedAt = &deletedAt.Time
	}
	return binding, nil
}
