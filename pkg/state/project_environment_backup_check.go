package state

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProjectEnvironmentBackupSnapshotReader exposes a consistent, read-only view
// of the destination environment, workload identities and backup catalog.
type ProjectEnvironmentBackupSnapshotReader interface {
	ReadProjectEnvironmentBackupSnapshot(ctx context.Context, accountID, projectID, slug string, explicitMaxAge bool,
		read func(context.Context, sqlc.DBTX, ProjectEnvironment, []App, bool) error) error
}

type ProjectEnvironmentBackupSnapshot struct {
	Environment  ProjectEnvironment
	Apps         []App
	ReleaseGraph bool
}

type ProjectBackupScheduleImpactSnapshotReader interface {
	ReadProjectBackupScheduleImpactSnapshot(ctx context.Context, accountID, projectID string, environmentIDs []string,
		read func(context.Context, sqlc.DBTX, []ProjectEnvironmentBackupSnapshot, bool) error) error
}

// ReadProjectBackupScheduleImpactSnapshot uses the same workload selection as
// the individual backup check for each protected environment in the project.
func (s *PgStore) ReadProjectBackupScheduleImpactSnapshot(ctx context.Context, accountID, projectID string, environmentIDs []string,
	read func(context.Context, sqlc.DBTX, []ProjectEnvironmentBackupSnapshot, bool) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		snapshots, complete, err := ReadProjectBackupScheduleSnapshots(ctx, tx, accountID, projectID, environmentIDs)
		if err != nil {
			return err
		}
		return read(ctx, tx, snapshots, complete)
	})
}

// ReadProjectBackupScheduleSnapshots reads the protected environment scope in a caller's transaction.
func ReadProjectBackupScheduleSnapshots(ctx context.Context, tx pgx.Tx, accountID, projectID string, environmentIDs []string) ([]ProjectEnvironmentBackupSnapshot, bool, error) {
	rows, err := tx.Query(ctx, `
		select e.id, e.account_id, e.project_id, e.slug, e.protected,
		       e.created_at, e.updated_at, e.promotion_backup_max_age_seconds, e.promotion_backup_policy_revision, e.promotion_backup_warn_before_seconds
		  from project_environments e join projects p on p.id=e.project_id
		 where p.account_id=$1 and e.project_id=$2 and e.protected
		   and ($3::text[] is null or e.id::text=any($3))
		 order by e.slug, e.id
	`, accountID, projectID, environmentIDs)
	if err != nil {
		return nil, false, err
	}
	environments, err := scanProjectEnvironments(rows)
	rows.Close()
	if err != nil {
		return nil, false, err
	}
	snapshots := make([]ProjectEnvironmentBackupSnapshot, 0, len(environments))
	complete := true
	for _, environment := range environments {
		// A failed environment read must not abort the other snapshots.
		var captured ProjectEnvironmentBackupSnapshot
		err := pgx.BeginFunc(ctx, tx, func(snapshot pgx.Tx) error {
			return readProjectEnvironmentBackupSnapshot(ctx, snapshot, accountID, environment, true,
				func(_ context.Context, _ sqlc.DBTX, env ProjectEnvironment, apps []App, graph bool) error {
					captured = ProjectEnvironmentBackupSnapshot{Environment: env, Apps: apps, ReleaseGraph: graph}
					return nil
				})
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			complete = false
			continue
		}
		snapshots = append(snapshots, captured)
	}
	return snapshots, complete, nil
}

func (s *PgStore) ReadProjectEnvironmentBackupSnapshot(ctx context.Context, accountID, projectID, slug string, explicitMaxAge bool,
	read func(context.Context, sqlc.DBTX, ProjectEnvironment, []App, bool) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		environment, err := projectEnvironmentBySlugDB(ctx, tx, accountID, projectID, slug)
		if err != nil {
			return err
		}
		return readProjectEnvironmentBackupSnapshot(ctx, tx, accountID, environment, explicitMaxAge, read)
	})
}

func readProjectEnvironmentBackupSnapshot(ctx context.Context, tx pgx.Tx, accountID string, environment ProjectEnvironment, explicitMaxAge bool,
	read func(context.Context, sqlc.DBTX, ProjectEnvironment, []App, bool) error) error {
	if !explicitMaxAge && environment.PromotionBackupMaxAgeSeconds == 0 {
		return read(ctx, tx, environment, nil, false)
	}
	ids, err := projectEnvironmentAppIDsDB(ctx, tx, accountID, environment.ProjectID, environment.Slug)
	if err != nil {
		return err
	}
	graph, err := activeProjectReleaseSetIDTx(ctx, tx, environment.ProjectID, environment.Slug)
	if err != nil {
		return err
	}
	// A binding can be prepared before its workload has a desired
	// configuration or a deployment in this environment.
	rows, err := tx.Query(ctx, `
		select a.id::text, a.slug, a.account_id::text, coalesce(a.org_id::text, '')
		from apps a
		where a.account_id=$1 and a.project_id=$2 and a.preview_of_slug is null and a.status<>'deleted'
		  and (a.id::text=any($3::text[]) or exists (
		    select 1 from managed_postgres_bindings b
		    where b.app_id=a.id and b.account_id=a.account_id and b.state<>'deleted'
		      and (b.scope=$4 or ($5::boolean and b.scope='default'))
		  ))
		order by a.slug, a.id
	`, accountID, environment.ProjectID, ids, environment.Slug, environment.Slug == "production" && graph == "")
	if err != nil {
		return err
	}
	apps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (App, error) {
		var app App
		err := row.Scan(&app.ID, &app.Slug, &app.AccountID, &app.OrgID)
		return app, err
	})
	if err != nil {
		return err
	}
	return read(ctx, tx, environment, apps, graph != "")
}
