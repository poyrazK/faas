package state

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectEnvironmentBackupAlertTarget struct {
	Environment                      ProjectEnvironment
	AccountID, ProjectSlug           string
	OrganizationID, OrganizationSlug string
	OwnerID, OwnerPlan, OwnerEmail   string
}

type ProjectEnvironmentBackupAlertEvaluator func(context.Context, sqlc.DBTX, ProjectEnvironmentBackupAlertTarget, []App, bool) (*api.ProjectEnvironmentBackupAlert, bool, error)

type ProjectEnvironmentBackupAlertDelivery struct {
	ID, Lease, EnvironmentID, OrganizationID, DatabaseID, ArchiveID, Stage string
	PolicyRevision, WarnBeforeSeconds                                      int64
	OpenedAt                                                               time.Time
	Attempts                                                               int16
}

type ProjectEnvironmentBackupAlertStore interface {
	EvaluateProjectEnvironmentBackupAlert(context.Context, time.Time, ProjectEnvironmentBackupAlertEvaluator) error
	ClaimProjectEnvironmentBackupAlert(context.Context, time.Time) (ProjectEnvironmentBackupAlertDelivery, error)
	ReadProjectEnvironmentBackupAlertDelivery(context.Context, ProjectEnvironmentBackupAlertDelivery, ProjectEnvironmentBackupAlertEvaluator) (ProjectEnvironmentBackupAlertTarget, *api.ProjectEnvironmentBackupAlert, error)
	SettleProjectEnvironmentBackupAlert(context.Context, ProjectEnvironmentBackupAlertDelivery, string, time.Time) error
	PruneProjectEnvironmentBackupAlerts(context.Context, time.Time) error
}

func (s *PgStore) EvaluateProjectEnvironmentBackupAlert(ctx context.Context, now time.Time, evaluate ProjectEnvironmentBackupAlertEvaluator) error {
	var evaluationErr error
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, `
			select e.id from project_environments e
			join project_environment_backup_alert_schedules q on q.environment_id=e.id
			where e.promotion_backup_warn_before_seconds > 0
			  and e.promotion_backup_warn_before_seconds < e.promotion_backup_max_age_seconds
			  and q.evaluate_at <= $1
			order by q.evaluate_at, q.environment_id limit 1 for share of e skip locked for update of q skip locked
		`, now).Scan(&id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			update project_environment_backup_alert_schedules set evaluate_at=$2 where environment_id=$1
		`, id, now.Add(time.Minute)); err != nil {
			return err
		}
		// A failing catalog read must leave other environments eligible for
		// this sweep. Commit the next check time independently of the result.
		evaluationErr = pgx.BeginFunc(ctx, tx, func(snapshot pgx.Tx) error {
			target, alert, ready, err := evaluateEnvironmentBackupAlert(ctx, snapshot, id, evaluate)
			if err != nil || alert == nil && !ready {
				return err
			}
			return recordEnvironmentBackupAlert(ctx, snapshot, target, alert, now)
		})
		return nil
	})
	if err != nil {
		return mapErr(err)
	}
	return evaluationErr
}

func evaluateEnvironmentBackupAlert(ctx context.Context, tx pgx.Tx, environmentID string, evaluate ProjectEnvironmentBackupAlertEvaluator) (ProjectEnvironmentBackupAlertTarget, *api.ProjectEnvironmentBackupAlert, bool, error) {
	var target ProjectEnvironmentBackupAlertTarget
	err := tx.QueryRow(ctx, `
		select e.id, e.project_id, e.slug, e.promotion_backup_max_age_seconds, e.promotion_backup_policy_revision,
		       e.promotion_backup_warn_before_seconds, p.account_id, p.slug, o.id,
		       case when o.personal_org then '' else o.slug end,
		       coalesce(a.id::text, ''), coalesce(a.plan, ''), coalesce(a.email::text, '')
		from project_environments e
		join projects p on p.id=e.project_id
		join orgs o on o.id=p.org_id
		left join accounts a on a.id=case when o.personal_org then o.personal_owner_account_id else (
		    select m.account_id from org_memberships m where m.org_id=o.id and m.role='owner' and m.removed_at is null
		) end and a.status in ('active','past_due') and a.deletion_requested_at is null and a.email_verified_at is not null
		where e.id=$1 and e.protected and e.promotion_backup_warn_before_seconds > 0
		  and e.promotion_backup_warn_before_seconds < e.promotion_backup_max_age_seconds
		  and not o.deleted_pending and o.deletion_requested_at is null
	`, environmentID).Scan(&target.Environment.ID, &target.Environment.ProjectID, &target.Environment.Slug,
		&target.Environment.PromotionBackupMaxAgeSeconds, &target.Environment.PromotionBackupPolicyRevision,
		&target.Environment.PromotionBackupWarnBeforeSeconds, &target.AccountID, &target.ProjectSlug,
		&target.OrganizationID, &target.OrganizationSlug, &target.OwnerID, &target.OwnerPlan, &target.OwnerEmail)
	if err != nil {
		return target, nil, false, mapErr(err)
	}
	if target.OwnerID == "" {
		return target, nil, false, nil
	}
	var alert *api.ProjectEnvironmentBackupAlert
	var ready bool
	err = readProjectEnvironmentBackupSnapshot(ctx, tx, target.AccountID, target.Environment, false,
		func(ctx context.Context, db sqlc.DBTX, _ ProjectEnvironment, apps []App, graph bool) error {
			var err error
			alert, ready, err = evaluate(ctx, db, target, apps, graph)
			return err
		})
	return target, alert, ready, err
}

func recordEnvironmentBackupAlert(ctx context.Context, tx pgx.Tx, target ProjectEnvironmentBackupAlertTarget, alert *api.ProjectEnvironmentBackupAlert, now time.Time) error {
	env := target.Environment
	var database, archive, stage string
	if alert != nil {
		first := alert.Databases[0]
		database, archive, stage = first.DatabaseID, first.ArchiveID, alert.Status
	}
	_, err := tx.Exec(ctx, `
		update project_environment_backup_alerts
		set resolved_at=$2, email_status=case when email_status='pending' then 'skipped' else email_status end, lease_token=null
		where environment_id=$1 and resolved_at is null
		  and (org_id, policy_revision, warn_before_seconds, database_id::text, archive_id::text, stage)
			  <> ($3::uuid, $4::bigint, $5::bigint, $6::text, $7::text, $8::text)
	`, env.ID, now, target.OrganizationID, env.PromotionBackupPolicyRevision, env.PromotionBackupWarnBeforeSeconds, database, archive, stage)
	if err != nil || alert == nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		insert into project_environment_backup_alerts
			(environment_id, org_id, policy_revision, warn_before_seconds, database_id, archive_id, stage, opened_at, available_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$8)
		on conflict on constraint project_environment_backup_alert_identity do update
		set resolved_at=null, email_status='pending', opened_at=$8, available_at=$8, attempts=0, lease_token=null
		where project_environment_backup_alerts.resolved_at is not null and project_environment_backup_alerts.email_status='skipped'
	`, env.ID, target.OrganizationID, env.PromotionBackupPolicyRevision, env.PromotionBackupWarnBeforeSeconds, database, archive, stage, now)
	return err
}

func (s *PgStore) ClaimProjectEnvironmentBackupAlert(ctx context.Context, now time.Time) (ProjectEnvironmentBackupAlertDelivery, error) {
	var delivery ProjectEnvironmentBackupAlertDelivery
	err := s.pool.QueryRow(ctx, `
		with candidate as (
			select a.id from project_environment_backup_alerts a
			join project_environments e on e.id=a.environment_id and e.protected
			join projects p on p.id=e.project_id and p.org_id=a.org_id
			where a.email_status='pending' and a.resolved_at is null and a.available_at <= $1
			  and e.promotion_backup_policy_revision=a.policy_revision
			  and e.promotion_backup_warn_before_seconds=a.warn_before_seconds
			  and a.warn_before_seconds < e.promotion_backup_max_age_seconds
			order by a.available_at, a.id limit 1 for update of a skip locked
		)
		update project_environment_backup_alerts a set lease_token=$2, available_at=$1::timestamptz + interval '1 minute', attempts=attempts+1
		from candidate where a.id=candidate.id
		returning a.id, a.lease_token, a.environment_id, a.org_id, a.database_id, a.archive_id, a.stage,
		          a.policy_revision, a.warn_before_seconds, a.opened_at, a.attempts
	`, now, uuid.NewString()).Scan(&delivery.ID, &delivery.Lease, &delivery.EnvironmentID, &delivery.OrganizationID,
		&delivery.DatabaseID, &delivery.ArchiveID, &delivery.Stage, &delivery.PolicyRevision, &delivery.WarnBeforeSeconds, &delivery.OpenedAt, &delivery.Attempts)
	return delivery, mapErr(err)
}

func (s *PgStore) ReadProjectEnvironmentBackupAlertDelivery(ctx context.Context, delivery ProjectEnvironmentBackupAlertDelivery, evaluate ProjectEnvironmentBackupAlertEvaluator) (ProjectEnvironmentBackupAlertTarget, *api.ProjectEnvironmentBackupAlert, error) {
	var target ProjectEnvironmentBackupAlertTarget
	var alert *api.ProjectEnvironmentBackupAlert
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var active bool
		if err := tx.QueryRow(ctx, `
			select resolved_at is null and email_status='pending' from project_environment_backup_alerts where id=$1 and lease_token=$2
		`, delivery.ID, delivery.Lease).Scan(&active); err != nil {
			return mapErr(err)
		}
		if !active {
			return ErrNotFound
		}
		var ready bool
		var err error
		target, alert, ready, err = evaluateEnvironmentBackupAlert(ctx, tx, delivery.EnvironmentID, evaluate)
		if err != nil {
			return err
		}
		if target.OrganizationID != delivery.OrganizationID || target.OwnerEmail == "" ||
			target.Environment.PromotionBackupPolicyRevision != delivery.PolicyRevision ||
			target.Environment.PromotionBackupWarnBeforeSeconds != delivery.WarnBeforeSeconds {
			return ErrNotFound
		}
		if alert == nil {
			if !ready {
				return ErrProjectEnvironmentBackupGateUnavailable
			}
			return ErrNotFound
		}
		if alert.Status != delivery.Stage || alert.Databases[0].DatabaseID != delivery.DatabaseID || alert.Databases[0].ArchiveID != delivery.ArchiveID {
			return ErrNotFound
		}
		return nil
	})
	return target, alert, err
}

func (s *PgStore) SettleProjectEnvironmentBackupAlert(ctx context.Context, delivery ProjectEnvironmentBackupAlertDelivery, status string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		update project_environment_backup_alerts
		set email_status=$3, lease_token=null, available_at=$4::timestamptz + least(attempts,5) * interval '1 minute'
		where id=$1 and lease_token=$2
	`, delivery.ID, delivery.Lease, status, now)
	return err
}

func (s *PgStore) PruneProjectEnvironmentBackupAlerts(ctx context.Context, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		update project_environment_backup_alerts a
		set resolved_at=$1, email_status=case when a.email_status='pending' then 'skipped' else a.email_status end, lease_token=null
		where a.id in (
			select stale.id from project_environment_backup_alerts stale
			join project_environments e on e.id=stale.environment_id
			join projects p on p.id=e.project_id
			where stale.resolved_at is null and (
				not e.protected or e.promotion_backup_warn_before_seconds >= e.promotion_backup_max_age_seconds
				or (p.org_id,e.promotion_backup_policy_revision,e.promotion_backup_warn_before_seconds)
					<> (stale.org_id,stale.policy_revision,stale.warn_before_seconds)
			)
			limit 256 for update of stale skip locked
		)
	`, now)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		delete from project_environment_backup_alerts where id in (
			select id from project_environment_backup_alerts where resolved_at < $1
			order by resolved_at, id limit 256 for update skip locked
		)
	`, now.AddDate(0, 0, -30))
	return err
}
