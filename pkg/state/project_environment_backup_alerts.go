package state

import (
	"context"
	"errors"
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
	Subjects                         []ProjectEnvironmentBackupAlertSubject
	RecipientEmail                   string
}

type ProjectEnvironmentBackupAlertSubject struct {
	AccountID, Plan, OwnerEmail string
}

type ProjectEnvironmentBackupEvaluation struct {
	Alert          *api.ProjectEnvironmentBackupAlert
	Status         api.ProjectEnvironmentBackupCoverageStatus
	FreshUntil     *time.Time
	RecipientEmail string
}

func (e ProjectEnvironmentBackupEvaluation) resolvesAlerts() bool {
	return e.Status == api.BackupCoverageHealthy || e.Status == api.BackupCoverageNotApplicable ||
		e.Status == api.BackupCoverageUnmonitored
}

type ProjectEnvironmentBackupAlertEvaluator func(context.Context, sqlc.DBTX, ProjectEnvironmentBackupAlertTarget, []App, bool) (ProjectEnvironmentBackupEvaluation, error)

// ErrProjectEnvironmentBackupAlertCheckFailed indicates a failed evaluation
// whose queue entry was already advanced.
var ErrProjectEnvironmentBackupAlertCheckFailed = errors.New("project environment backup alert check failed")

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

type ProjectEnvironmentBackupAlertQuery struct {
	OrganizationID, AccountID, AfterEnvironmentID string
	ProjectIDs, EnvironmentIDs                    []string
	Limit                                         int
}

type ProjectEnvironmentBackupAlertCandidate struct {
	Project                    Project
	EnvironmentID, Environment string
}

// ListProjectEnvironmentBackupAlertCandidates returns unresolved alert
// destinations within the caller's inventory. The environment UUID is a
// stable page boundary even when a warning is updated or resolved.
func (s *PgStore) ListProjectEnvironmentBackupAlertCandidates(ctx context.Context, q ProjectEnvironmentBackupAlertQuery) ([]ProjectEnvironmentBackupAlertCandidate, error) {
	rows, err := s.pool.Query(ctx, `
		select e.id, e.slug, p.id, p.slug, p.account_id
		from project_environments e join projects p on p.id=e.project_id
		where p.org_id=$1 and e.protected
		  and e.promotion_backup_warn_before_seconds > 0
		  and e.promotion_backup_warn_before_seconds < e.promotion_backup_max_age_seconds
		  and ($2::text='' or p.account_id=nullif($2, '')::uuid)
		  and ($3::text[] is null or p.id::text=any($3))
		  and ($4::text[] is null or e.id::text=any($4))
		  and ($5::text='' or e.id>nullif($5, '')::uuid)
		  and exists (
		      select 1 from project_environment_backup_alerts a
		      where a.environment_id=e.id and a.org_id=p.org_id and a.resolved_at is null
		        and a.policy_revision=e.promotion_backup_policy_revision
		        and a.warn_before_seconds=e.promotion_backup_warn_before_seconds
		  )
		order by e.id limit $6
	`, q.OrganizationID, q.AccountID, q.ProjectIDs, q.EnvironmentIDs, q.AfterEnvironmentID, q.Limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var result []ProjectEnvironmentBackupAlertCandidate
	for rows.Next() {
		var row ProjectEnvironmentBackupAlertCandidate
		if err := rows.Scan(&row.EnvironmentID, &row.Environment, &row.Project.ID, &row.Project.Slug, &row.Project.AccountID); err != nil {
			return nil, mapErr(err)
		}
		row.Project.OrgID = q.OrganizationID
		result = append(result, row)
	}
	return result, mapErr(rows.Err())
}

func (s *PgStore) EvaluateProjectEnvironmentBackupAlert(ctx context.Context, now time.Time, evaluate ProjectEnvironmentBackupAlertEvaluator) error {
	var id, orgID string
	var revision, warnBefore int64
	var nextAt time.Time
	// Move the due time before reading evidence so a stalled or interrupted
	// evaluator cannot leave this environment at the front of the queue.
	err := s.pool.QueryRow(ctx, `
		with candidate as (
		    select e.id, p.org_id, e.promotion_backup_policy_revision, e.promotion_backup_warn_before_seconds
		    from project_environments e join projects p on p.id=e.project_id
		    join project_environment_backup_alert_schedules q on q.environment_id=e.id
		    where e.promotion_backup_warn_before_seconds > 0
		      and e.promotion_backup_warn_before_seconds < e.promotion_backup_max_age_seconds
		      and q.evaluate_at <= $1
		    order by q.evaluate_at, q.environment_id limit 1 for share of e skip locked for update of q skip locked
		)
		update project_environment_backup_alert_schedules q
		set evaluate_at=$1::timestamptz + interval '2 minutes'
		from candidate c where q.environment_id=c.id
		returning q.environment_id, c.org_id, c.promotion_backup_policy_revision,
		          c.promotion_backup_warn_before_seconds, q.evaluate_at
	`, now).Scan(&id, &orgID, &revision, &warnBefore, &nextAt)
	if err != nil {
		return mapErr(err)
	}
	settle := func(ctx context.Context, db sqlc.DBTX, status string, successful bool, freshUntil *time.Time) error {
		_, err := db.Exec(ctx, `
			update project_environment_backup_alert_schedules q
			set evaluate_at=$2::timestamptz + interval '1 minute', last_attempted_at=$2,
			    last_successful_check_at=case when $7::boolean then $2
			        when (evaluated_org_id,evaluated_policy_revision,evaluated_warn_before_seconds)=($3::uuid,$4::bigint,$5::bigint)
			        then last_successful_check_at end,
			    evaluated_org_id=$3, evaluated_policy_revision=$4, evaluated_warn_before_seconds=$5,
			    evaluation_status=$6, fresh_until=$8
			where q.environment_id=$1 and q.evaluate_at=$9
			  and exists (
			      select 1 from project_environments e join projects p on p.id=e.project_id
			      where e.id=q.environment_id and p.org_id=$3
			        and e.promotion_backup_policy_revision=$4 and e.promotion_backup_warn_before_seconds=$5
			  )
		`, id, now, orgID, revision, warnBefore, status, successful, freshUntil, nextAt)
		return err
	}
	var evaluationErr error
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		var current bool
		err := tx.QueryRow(ctx, `
			select true
			from project_environments e join projects p on p.id=e.project_id
			join project_environment_backup_alert_schedules q on q.environment_id=e.id
			where e.id=$1 and q.evaluate_at=$2 and p.org_id=$3
			  and e.promotion_backup_policy_revision=$4 and e.promotion_backup_warn_before_seconds=$5
			for share of e skip locked for update of q skip locked
		`, id, nextAt, orgID, revision, warnBefore).Scan(&current)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var outcome ProjectEnvironmentBackupEvaluation
		// A failure rolls back alert updates while preserving the attempt.
		evaluationErr = pgx.BeginFunc(ctx, tx, func(snapshot pgx.Tx) error {
			target, result, err := evaluateEnvironmentBackupAlert(ctx, snapshot, id, evaluate)
			outcome = result
			if err != nil || result.Alert == nil && !result.resolvesAlerts() {
				return err
			}
			return recordEnvironmentBackupAlert(ctx, snapshot, target, result, now)
		})
		status := string(outcome.Status)
		successful := evaluationErr == nil && outcome.Status.EvidenceRead()
		if evaluationErr != nil {
			status, outcome.FreshUntil = "failed", nil
		}
		return settle(ctx, tx, status, successful, outcome.FreshUntil)
	})
	if err != nil {
		if cause := ctx.Err(); cause != nil {
			// A canceled query can close the transaction's connection. Record
			// the failed attempt separately if the schedule still belongs to us.
			retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if settleErr := settle(retryCtx, s.pool, "failed", false, nil); settleErr != nil {
				return errors.Join(cause, mapErr(err), settleErr)
			}
			return errors.Join(ErrProjectEnvironmentBackupAlertCheckFailed, cause, mapErr(err))
		}
		return mapErr(err)
	}
	if evaluationErr != nil {
		return errors.Join(ErrProjectEnvironmentBackupAlertCheckFailed, evaluationErr)
	}
	return nil
}

func evaluateEnvironmentBackupAlert(ctx context.Context, tx pgx.Tx, environmentID string, evaluate ProjectEnvironmentBackupAlertEvaluator) (ProjectEnvironmentBackupAlertTarget, ProjectEnvironmentBackupEvaluation, error) {
	var target ProjectEnvironmentBackupAlertTarget
	err := tx.QueryRow(ctx, `
		select e.id, e.project_id, e.slug, e.promotion_backup_max_age_seconds, e.promotion_backup_policy_revision,
		       e.promotion_backup_warn_before_seconds, p.account_id, p.slug, o.id,
		       case when o.personal_org then '' else o.slug end
		from project_environments e
		join projects p on p.id=e.project_id
		join orgs o on o.id=p.org_id
		where e.id=$1 and e.protected and e.promotion_backup_warn_before_seconds > 0
		  and e.promotion_backup_warn_before_seconds < e.promotion_backup_max_age_seconds
		  and not o.deleted_pending and o.deletion_requested_at is null
	`, environmentID).Scan(&target.Environment.ID, &target.Environment.ProjectID, &target.Environment.Slug,
		&target.Environment.PromotionBackupMaxAgeSeconds, &target.Environment.PromotionBackupPolicyRevision,
		&target.Environment.PromotionBackupWarnBeforeSeconds, &target.AccountID, &target.ProjectSlug,
		&target.OrganizationID, &target.OrganizationSlug)
	if err != nil {
		return target, ProjectEnvironmentBackupEvaluation{}, mapErr(err)
	}
	target.Subjects, err = readEnvironmentBackupAlertSubjects(ctx, tx, target.OrganizationID)
	if err != nil {
		return target, ProjectEnvironmentBackupEvaluation{}, err
	}
	if len(target.Subjects) == 0 {
		return target, ProjectEnvironmentBackupEvaluation{Status: api.BackupCoverageUnknown}, nil
	}
	var result ProjectEnvironmentBackupEvaluation
	err = readProjectEnvironmentBackupSnapshot(ctx, tx, target.AccountID, target.Environment, false,
		func(ctx context.Context, db sqlc.DBTX, _ ProjectEnvironment, apps []App, graph bool) error {
			var err error
			result, err = evaluate(ctx, db, target, apps, graph)
			return err
		})
	return target, result, err
}

func readEnvironmentBackupAlertSubjects(ctx context.Context, tx pgx.Tx, orgID string) ([]ProjectEnvironmentBackupAlertSubject, error) {
	// The policy can be managed by verified owners and admins. Only owners
	// can receive its email. Preserve their membership order for delivery.
	rows, err := tx.Query(ctx, `
		select a.id::text, a.plan, case when member.is_owner then coalesce(a.email::text, '') else '' end
		from orgs o
		join lateral (
		    select o.personal_owner_account_id as account_id, true as is_owner, null::timestamptz as joined_at
		    where o.personal_org
		    union all
		    select m.account_id, m.role='owner', m.joined_at
		    from org_memberships m
		    where m.org_id=o.id and not o.personal_org and m.removed_at is null and m.role in ('owner','admin')
		) member on true
		join accounts a on a.id=member.account_id
		where o.id=$1 and a.status in ('active','past_due')
		  and a.deletion_requested_at is null and a.email_verified_at is not null
		order by member.joined_at, a.id
	`, orgID)
	if err != nil {
		return nil, mapErr(err)
	}
	subjects, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ProjectEnvironmentBackupAlertSubject])
	return subjects, mapErr(err)
}

func recordEnvironmentBackupAlert(ctx context.Context, tx pgx.Tx, target ProjectEnvironmentBackupAlertTarget, result ProjectEnvironmentBackupEvaluation, now time.Time) error {
	env := target.Environment
	alert := result.Alert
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
	emailStatus := "skipped"
	if result.RecipientEmail != "" {
		emailStatus = "pending"
	}
	_, err = tx.Exec(ctx, `
		insert into project_environment_backup_alerts as existing
			(environment_id, org_id, policy_revision, warn_before_seconds, database_id, archive_id, stage, opened_at, available_at, email_status)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$8,$9)
		on conflict on constraint project_environment_backup_alert_identity do update
		set resolved_at=null,
		    email_status=case when existing.email_status='skipped' then excluded.email_status else existing.email_status end,
		    opened_at=case when existing.email_status='skipped' then excluded.opened_at else existing.opened_at end,
		    available_at=case when existing.email_status='skipped' then excluded.available_at else existing.available_at end,
		    attempts=case when existing.email_status='skipped' then 0 else existing.attempts end,
		    lease_token=null
		where existing.resolved_at is not null
		   or (existing.email_status='skipped' and excluded.email_status='pending')
	`, env.ID, target.OrganizationID, env.PromotionBackupPolicyRevision, env.PromotionBackupWarnBeforeSeconds, database, archive, stage, now, emailStatus)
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
		var result ProjectEnvironmentBackupEvaluation
		var err error
		target, result, err = evaluateEnvironmentBackupAlert(ctx, tx, delivery.EnvironmentID, evaluate)
		if err != nil {
			return err
		}
		if target.OrganizationID != delivery.OrganizationID ||
			target.Environment.PromotionBackupPolicyRevision != delivery.PolicyRevision ||
			target.Environment.PromotionBackupWarnBeforeSeconds != delivery.WarnBeforeSeconds {
			return ErrNotFound
		}
		alert = result.Alert
		if alert == nil {
			if !result.resolvesAlerts() {
				return ErrProjectEnvironmentBackupGateUnavailable
			}
			return ErrNotFound
		}
		target.RecipientEmail = result.RecipientEmail
		if target.RecipientEmail == "" {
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
