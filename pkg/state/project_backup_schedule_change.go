package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectBackupScheduleChangeStore interface {
	CreateProjectBackupScheduleChange(context.Context, string, string, string, []string, api.ProjectBackupScheduleChangePlan) error
	ProjectBackupScheduleChange(context.Context, string, string, string, string) (StoredProjectBackupScheduleChange, error)
	WithProjectBackupScheduleChangeTx(context.Context, func(pgx.Tx) error) error
}

type StoredProjectBackupScheduleChange struct {
	Fingerprint    string
	EnvironmentIDs []string
	Plan           api.ProjectBackupScheduleChangePlan
	Receipt        *api.ProjectBackupScheduleChangeReceipt
}

// WithProjectBackupScheduleChangeTx retries concurrent plan or schedule writes.
func (s *PgStore) WithProjectBackupScheduleChangeTx(ctx context.Context, run func(pgx.Tx) error) error {
	for attempt := 0; ; attempt++ {
		err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.Serializable}, run)
		var dbErr *pgconn.PgError
		if attempt >= 2 || !errors.As(err, &dbErr) || dbErr.Code != "40001" && dbErr.Code != "40P01" {
			return err
		}
	}
}

func (s *PgStore) CreateProjectBackupScheduleChange(ctx context.Context, owner, org, fingerprint string, environmentIDs []string, plan api.ProjectBackupScheduleChangePlan) error {
	_, err := s.pool.Exec(ctx, `
		WITH expired AS (
			DELETE FROM native_postgres_backup_schedule_changes WHERE id IN (
				SELECT id FROM native_postgres_backup_schedule_changes
				WHERE project_id=$3 AND receipt IS NULL AND expires_at < clock_timestamp() - interval '1 day'
				ORDER BY expires_at LIMIT 50 FOR UPDATE SKIP LOCKED
			)
		)
		INSERT INTO native_postgres_backup_schedule_changes (id, database_id, project_id, owner_id, org_id, fingerprint, expires_at, plan, environment_ids)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,coalesce($9::text[],'{}'))
	`, plan.ID, plan.Impact.DatabaseID, plan.Impact.ProjectID, owner, org, fingerprint, plan.ExpiresAt, plan, environmentIDs)
	return err
}

func (s *PgStore) ProjectBackupScheduleChange(ctx context.Context, owner, org, projectID, planID string) (StoredProjectBackupScheduleChange, error) {
	return readProjectBackupScheduleChange(ctx, s.pool, owner, org, projectID, planID, false)
}

func LockProjectBackupScheduleChange(ctx context.Context, tx pgx.Tx, owner, org, projectID, planID string) (StoredProjectBackupScheduleChange, error) {
	return readProjectBackupScheduleChange(ctx, tx, owner, org, projectID, planID, true)
}

func readProjectBackupScheduleChange(ctx context.Context, db sqlc.DBTX, owner, org, projectID, planID string, lock bool) (StoredProjectBackupScheduleChange, error) {
	var change StoredProjectBackupScheduleChange
	query := `SELECT fingerprint, environment_ids, plan, receipt FROM native_postgres_backup_schedule_changes
		WHERE owner_id=$1 AND org_id=$2 AND project_id=$3 AND id=$4`
	if lock {
		query += " FOR UPDATE"
	}
	var receipt []byte
	err := db.QueryRow(ctx, query, owner, org, projectID, planID).Scan(&change.Fingerprint, &change.EnvironmentIDs, &change.Plan, &receipt)
	if err == nil && receipt != nil {
		err = json.Unmarshal(receipt, &change.Receipt)
	}
	return change, mapErr(err)
}

func WriteProjectBackupScheduleChangeReceipt(ctx context.Context, tx pgx.Tx, receipt api.ProjectBackupScheduleChangeReceipt) error {
	tag, err := tx.Exec(ctx, `UPDATE native_postgres_backup_schedule_changes SET receipt=$2 WHERE id=$1 AND receipt IS NULL`, receipt.PlanID, receipt)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return err
}

func ProjectBackupScheduleChangeTime(ctx context.Context, tx pgx.Tx) (time.Time, error) {
	var now time.Time
	err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
	return now.UTC(), err
}

func ReadProjectBackupScheduleChangeSchedule(ctx context.Context, tx pgx.Tx, databaseID, org string, lock bool) (sqlc.NativePostgresBackupSchedule, error) {
	query := `SELECT account_id::text FROM managed_postgres_databases WHERE id=$1 AND org_id::text=$2 AND state='ready'`
	if lock {
		// New managed bindings take a key-share lock on this database.
		query += " FOR UPDATE"
	}
	var owner string
	if err := tx.QueryRow(ctx, query, databaseID, org).Scan(&owner); err != nil {
		return sqlc.NativePostgresBackupSchedule{}, mapErr(err)
	}
	id, err := parsePgUUID(databaseID)
	if err != nil {
		return sqlc.NativePostgresBackupSchedule{}, err
	}
	q := sqlc.New()
	if lock {
		row, err := q.LockNativePostgresBackupRefreshSchedule(ctx, tx, sqlc.LockNativePostgresBackupRefreshScheduleParams{DatabaseID: id, OrgID: org, OwnerID: owner})
		return row, mapErr(err)
	}
	row, err := q.GetNativePostgresBackupSchedule(ctx, tx, sqlc.GetNativePostgresBackupScheduleParams{DatabaseID: id, OrgID: org, OwnerID: owner})
	return row, mapErr(err)
}

func ApplyReviewedBackupScheduleTime(ctx context.Context, tx pgx.Tx, row sqlc.NativePostgresBackupSchedule, minute int16, next, expires time.Time) (time.Time, string, error) {
	var applied time.Time
	var revision string
	err := tx.QueryRow(ctx, `
		WITH now AS (SELECT clock_timestamp() AS at)
		UPDATE native_postgres_backup_schedules s
		SET utc_minute=$3, next_run_at=$4, retry_at=$4, configuration_id=gen_random_uuid()
		FROM now
		WHERE database_id=$1 AND configuration_id=$2 AND run_id IS NULL AND NOT refresh_run
			AND (lease_until IS NULL OR lease_until <= now.at) AND $4::timestamptz > now.at AND $5::timestamptz > now.at
		RETURNING now.at, s.configuration_id::text
	`, row.DatabaseID, row.ConfigurationID, minute, next, expires).Scan(&applied, &revision)
	return applied.UTC(), revision, mapErr(err)
}

func LockReviewedBackupDestination(ctx context.Context, tx pgx.Tx, row sqlc.NativePostgresBackupSchedule) error {
	var id string
	err := tx.QueryRow(ctx, `
		SELECT b.id::text FROM object_buckets b
		JOIN apps a ON a.id=b.app_id AND a.account_id=b.account_id AND a.org_id::text=$4 AND a.status<>'deleted'
		WHERE b.id=$1 AND b.account_id=$2 AND b.app_id=$3 AND b.org_id::text=$4
			AND b.state='ready' AND NOT b.public_read AND COALESCE(b.serve_at,'')=''
		FOR SHARE OF b, a
	`, row.BucketID, row.BucketAccountID, row.BucketAppID, row.OrgID).Scan(&id)
	return mapErr(err)
}

// HasUnreviewedProtectedBackupConsumers uses the promotion scope resolver for each
// possible protected consumer. It returns only a verdict, including across projects.
func HasUnreviewedProtectedBackupConsumers(ctx context.Context, tx pgx.Tx, databaseID string, reviewedIDs []string) (bool, error) {
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT e.id, p.account_id, e.project_id, e.slug, e.protected,
		       e.created_at, e.updated_at, e.promotion_backup_max_age_seconds, e.promotion_backup_policy_revision, e.promotion_backup_warn_before_seconds
		FROM managed_postgres_bindings b
		JOIN apps a ON a.id=b.app_id AND a.account_id=b.account_id AND a.status<>'deleted'
		JOIN project_environments e ON e.project_id=a.project_id AND e.protected
		  AND (e.slug=b.scope OR (e.slug='production' AND b.scope='default'))
		JOIN projects p ON p.id=e.project_id
		WHERE b.database_id=$1 AND b.state<>'deleted' AND NOT (e.id::text=ANY($2::text[]))
		ORDER BY e.id
	`, databaseID, reviewedIDs)
	if err != nil {
		return false, err
	}
	environments, err := scanProjectEnvironments(rows)
	rows.Close()
	if err != nil {
		return false, err
	}
	for _, environment := range environments {
		var bound bool
		err := readProjectEnvironmentBackupSnapshot(ctx, tx, environment.AccountID, environment, true,
			func(ctx context.Context, db sqlc.DBTX, env ProjectEnvironment, apps []App, graph bool) error {
				var err error
				bound, err = hasReviewedBackupDatabaseBinding(ctx, db, env, apps, graph, databaseID)
				return err
			})
		if err != nil || bound {
			return bound, err
		}
	}
	return false, nil
}

func hasReviewedBackupDatabaseBinding(ctx context.Context, db sqlc.DBTX, env ProjectEnvironment, apps []App, graph bool, databaseID string) (bool, error) {
	projectID, err := parsePgUUID(env.ProjectID)
	if err != nil {
		return false, err
	}
	params := sqlc.ReadProjectPromotionPostgresBackupSnapshotParams{ProjectID: projectID, Environment: env.Slug, ReleaseGraph: graph}
	for _, app := range apps {
		appID, err := parsePgUUID(app.ID)
		if err != nil {
			return false, err
		}
		accountID, err := parsePgUUID(app.AccountID)
		if err != nil {
			return false, err
		}
		params.AppIds = append(params.AppIds, appID)
		params.AppAccountIds = append(params.AppAccountIds, accountID)
		params.AppOrgIds = append(params.AppOrgIds, app.OrgID)
	}
	snapshot, err := sqlc.New().ReadProjectPromotionPostgresBackupSnapshot(ctx, db, params)
	if err != nil {
		return false, err
	}
	if snapshot.WorkloadCount != int64(len(apps)) {
		return false, errors.New("protected backup consumer scope is incomplete")
	}
	var bindings []struct {
		DatabaseID string `json:"database_id"`
	}
	if err := json.Unmarshal(snapshot.Bindings, &bindings); err != nil {
		return false, err
	}
	for _, binding := range bindings {
		if binding.DatabaseID == databaseID {
			return true, nil
		}
	}
	return false, nil
}
