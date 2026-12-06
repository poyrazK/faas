package state

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// SingleWriterReleasePin binds an opt-in standalone app lane to the exact
// operation. The provider identity/credential generation live in the
// separately persisted operation intent.
type SingleWriterReleasePin struct {
	Operation, Account, App, Database, Binding, Source, Target string
	Provider, Dataset, Fingerprint                             string
	DatabaseGeneration, BindingGeneration                      int64
}

// SingleWriterCatalog exposes only the query method used by the retained
// intent journal; callers cannot obtain a pool or begin a transaction.
func (s *PgStore) SingleWriterCatalog() interface {
	QueryRow(context.Context, string, ...any) pgx.Row
} {
	return s.pool
}

func (s *PgStore) FenceSingleWriterRelease(ctx context.Context, p SingleWriterReleasePin) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Touch the app row so that a transaction with an older snapshot cannot
	// acquire the app lock and miss the installed lane.
	tag, err := tx.Exec(ctx, `UPDATE apps SET id=id WHERE id=$1::uuid AND account_id=$2::uuid AND org_id IS NULL
 AND project_id IS NULL AND status='active' AND managed_postgres_admission_cutover_id IS NULL`, p.App, p.Account)
	if err != nil {
		return "", mapErr(err)
	}
	if tag.RowsAffected() != 1 {
		return "", ErrConflict
	}
	var op, previous, phase string
	err = tx.QueryRow(ctx, `SELECT intent_id::text,target_id::text,phase FROM single_writer_release_runtime WHERE app_id=$1::uuid FOR UPDATE`, p.App).Scan(&op, &previous, &phase)
	if err == nil && op == p.Operation {
		if err := validateSingleWriterPin(ctx, tx, p); err != nil {
			return "", err
		}
		return p.Operation, tx.Commit(ctx)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", mapErr(err)
	}
	if err == nil && (phase != "published" || previous != p.Source) {
		return "", ErrConflict
	}
	// Lock the dataset while checking the one-binding prerequisite. The
	// binding trigger takes a conflicting lock for create/rotation.
	var locked string
	if err := tx.QueryRow(ctx, "SELECT id::text FROM managed_postgres_databases WHERE id=$1::uuid FOR UPDATE", p.Database).Scan(&locked); err != nil {
		return "", mapErr(err)
	}
	if err := validateSingleWriterPin(ctx, tx, p); err != nil {
		return "", err
	}
	var eligible bool
	err = tx.QueryRow(ctx, `SELECT
 EXISTS(SELECT 1 FROM deployments WHERE id=$2::uuid AND app_id=$1::uuid AND scope='default'
  AND status='live' AND deleted_at IS NULL AND traffic_percent=100)
 AND (SELECT count(*) FROM deployments WHERE app_id=$1::uuid AND status='live' AND deleted_at IS NULL AND traffic_percent>0)=1
 AND EXISTS(SELECT 1 FROM deployments WHERE id=$3::uuid AND app_id=$1::uuid AND scope='default'
  AND status='live' AND deleted_at IS NULL AND traffic_percent=0 AND rootfs_key<>''
  AND COALESCE(override_env_secrets,'{}')='{}' AND NOT (COALESCE(override_env,'{}') ? 'DATABASE_URL')
  AND sidecars='[]' AND NOT rollback_on_5xx)
 AND NOT EXISTS(SELECT 1 FROM instances WHERE deployment_id=$3::uuid)
 AND NOT EXISTS(SELECT 1 FROM deployment_release_secret_snapshots WHERE deployment_id=$3::uuid)
 AND (SELECT count(*) FROM app_secrets WHERE app_id=$1::uuid)=1
 AND EXISTS(SELECT 1 FROM app_secrets WHERE app_id=$1::uuid AND scope='default' AND key='DATABASE_URL'
  AND managed_postgres_binding_id=$4::uuid)`, p.App, p.Source, p.Target, p.Binding).Scan(&eligible)
	if err != nil {
		return "", mapErr(err)
	}
	if !eligible {
		return "", ErrConflict
	}
	tag, err = tx.Exec(ctx, `INSERT INTO single_writer_release_runtime(app_id,intent_id,database_id,binding_id,source_id,target_id,phase)
VALUES($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5::uuid,$6::uuid,'fenced')
ON CONFLICT(app_id) DO UPDATE SET intent_id=EXCLUDED.intent_id,source_id=EXCLUDED.source_id,target_id=EXCLUDED.target_id,phase='fenced'
WHERE single_writer_release_runtime.phase='published' AND single_writer_release_runtime.database_id=EXCLUDED.database_id
AND single_writer_release_runtime.binding_id=EXCLUDED.binding_id AND single_writer_release_runtime.target_id=EXCLUDED.source_id`,
		p.App, p.Operation, p.Database, p.Binding, p.Source, p.Target)
	if err != nil {
		return "", mapErr(err)
	}
	if tag.RowsAffected() != 1 {
		return "", ErrConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return "", mapErr(err)
	}
	return p.Operation, nil
}

type singleWriterQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func validateSingleWriterPin(ctx context.Context, db singleWriterQueryer, p SingleWriterReleasePin) error {
	var valid bool
	err := db.QueryRow(ctx, `SELECT EXISTS(
 SELECT 1 FROM managed_postgres_bindings b JOIN managed_postgres_databases d ON d.id=b.database_id
 WHERE b.id=$1::uuid AND b.database_id=$2::uuid AND b.app_id=$3::uuid
 AND b.account_id=$4::uuid AND d.account_id=$4::uuid AND b.database_account_id=$4::uuid
 AND b.state='ready' AND b.access='read_write' AND b.scope='default' AND b.environment_key='DATABASE_URL'
 AND b.credential_generation=$5 AND b.rotation_previous_generation IS NULL AND b.connection_limit=0
 AND b.cutover_id IS NULL AND d.cutover_id IS NULL AND d.state='ready' AND d.availability='single_zone'
 AND d.backend_id=$6 AND d.backend_fingerprint=$7 AND COALESCE(d.data_resource_id,d.provider_resource_id)=$8
 AND d.desired_generation=$9 AND d.observed_generation=$9)
 AND (SELECT count(*) FROM managed_postgres_bindings WHERE database_id=$2::uuid AND state<>'deleted')=1
 AND (SELECT count(*) FROM managed_postgres_bindings WHERE app_id=$3::uuid AND state<>'deleted')=1`,
		p.Binding, p.Database, p.App, p.Account, p.BindingGeneration, p.Provider, p.Fingerprint, p.Dataset, p.DatabaseGeneration).Scan(&valid)
	if err != nil {
		return mapErr(err)
	}
	if !valid {
		return ErrConflict
	}
	return nil
}

func (s *PgStore) ValidateSingleWriterRelease(ctx context.Context, p SingleWriterReleasePin) (string, error) {
	if err := validateSingleWriterPin(ctx, s.pool, p); err != nil {
		return "", err
	}
	var phase string
	err := s.pool.QueryRow(ctx, `SELECT phase FROM single_writer_release_runtime
WHERE app_id=$1::uuid AND intent_id=$2::uuid AND database_id=$3::uuid AND binding_id=$4::uuid
AND source_id=$5::uuid AND target_id=$6::uuid`, p.App, p.Operation, p.Database, p.Binding, p.Source, p.Target).Scan(&phase)
	return phase, mapErr(err)
}

func (s *PgStore) DeliverSingleWriterRelease(ctx context.Context, p SingleWriterReleasePin, secret AppSecret) error {
	if secret.AccountID != p.Account || secret.AppID != p.App || secret.Scope != "default" || secret.Key != "DATABASE_URL" || len(secret.Ciphertext) == 0 || secret.Kid == "" || secret.ValueHash == "" {
		return ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var phase string
	if err := tx.QueryRow(ctx, `SELECT phase FROM single_writer_release_runtime WHERE app_id=$1::uuid AND intent_id=$2::uuid
AND source_id=$3::uuid AND target_id=$4::uuid FOR UPDATE`, p.App, p.Operation, p.Source, p.Target).Scan(&phase); err != nil {
		return mapErr(err)
	}
	if err := validateSingleWriterPin(ctx, tx, p); err != nil {
		return err
	}
	if phase == "delivered" || phase == "published" {
		return tx.Commit(ctx)
	}
	if phase != "fenced" {
		return ErrConflict
	}
	// Pin only the ciphertext to the immutable target. Never change the
	// app-wide binding or write the new credential into app_secrets.
	if err := pinReleaseSecretsDB(ctx, tx, p.Target, []releaseSecretVersion{releaseSecretFromRow(p.App, releaseSecretRow(secret))}); err != nil {
		return mapErr(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE single_writer_release_runtime SET phase='delivered' WHERE app_id=$1::uuid AND intent_id=$2::uuid`, p.App, p.Operation); err != nil {
		return mapErr(err)
	}
	return mapErr(tx.Commit(ctx))
}

func (s *PgStore) FinishSingleWriterRelease(ctx context.Context, p SingleWriterReleasePin) error {
	tag, err := s.pool.Exec(ctx, `UPDATE single_writer_release_runtime r SET phase='published'
 WHERE app_id=$1::uuid AND intent_id=$2::uuid AND target_id=$3::uuid AND phase IN ('delivered','published')
 AND EXISTS(SELECT 1 FROM deployments t WHERE t.id=r.target_id AND t.app_id=r.app_id AND t.status='live'
  AND t.deleted_at IS NULL AND t.traffic_percent=100)
 AND NOT EXISTS(SELECT 1 FROM deployments o WHERE o.app_id=r.app_id AND o.id<>r.target_id
  AND o.status='live' AND o.deleted_at IS NULL AND o.traffic_percent>0)`, p.App, p.Operation, p.Target)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

// This check is made when constructing the exact deployment's cold/wake
// configuration. Cached launches are separately stopped by the instance SQL
// trigger; the app-wide admission check blocks all wakes while fenced.
func checkSingleWriterRuntimeValues(ctx context.Context, db singleWriterQueryer, appID, deploymentID string) error {
	var allowed bool
	err := db.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM single_writer_release_runtime
WHERE app_id=$1::uuid AND (phase<>'published' OR target_id<>$2::uuid))`, appID, deploymentID).Scan(&allowed)
	if err != nil {
		return mapErr(err)
	}
	if !allowed {
		return ErrManagedPostgresAdmissionFenced
	}
	return nil
}

func (s *PgStore) LastSingleWriterDeployment(ctx context.Context, app string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `SELECT target_id::text FROM single_writer_release_runtime WHERE app_id=$1::uuid AND phase='published'`, app).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, mapErr(err)
}

// CheckSingleWriterPublicRoute reads the authoritative lane, not cached
// weights. A pinned deployment must match the released writer exactly.
func (s *PgStore) CheckSingleWriterPublicRoute(ctx context.Context, appID, deploymentID string) error {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM single_writer_release_runtime
WHERE app_id=$1::uuid AND (phase<>'published' OR ($2<>'' AND target_id::text<>$2)))`, appID, deploymentID).Scan(&ok)
	if err != nil {
		return mapErr(err)
	}
	if !ok {
		return ErrManagedPostgresAdmissionFenced
	}
	return nil
}

// SingleWriterPublicTarget pins ordinary hosts as well as explicit revision
// URLs, so weighted routing cannot fall back to a warm retired deployment.
func (s *PgStore) SingleWriterPublicTarget(ctx context.Context, appID, requested string) (string, error) {
	var id, phase string
	err := s.pool.QueryRow(ctx, `SELECT target_id::text,phase FROM single_writer_release_runtime WHERE app_id=$1::uuid`, appID).Scan(&id, &phase)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", mapErr(err)
	}
	if phase != "published" || (requested != "" && requested != id) {
		return "", ErrManagedPostgresAdmissionFenced
	}
	return id, nil
}
