package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectEnvironmentBackupCoverageRecord struct {
	Environment ProjectEnvironment
	ProjectSlug string
	Workloads   []api.ProjectEnvironmentBackupWorkload

	NextCheckAt, LastAttemptedAt, LastSuccessfulCheckAt, FreshUntil *time.Time
	EvaluatedOrgID                                                  string
	EvaluatedRevision, EvaluatedWarnBefore                          int64
	EvaluationStatus                                                string
}

// ListProjectEnvironmentBackupCoverage reads evaluation evidence and current
// workload identities in one snapshot so callers can enforce workload consent.
func (s *PgStore) ListProjectEnvironmentBackupCoverage(ctx context.Context, q ProjectEnvironmentBackupAlertQuery) ([]ProjectEnvironmentBackupCoverageRecord, error) {
	var records []ProjectEnvironmentBackupCoverageRecord
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select e.id, e.slug, e.project_id, p.account_id, p.slug,
			       e.promotion_backup_max_age_seconds, e.promotion_backup_policy_revision, e.promotion_backup_warn_before_seconds,
			       s.evaluate_at, s.last_attempted_at, s.last_successful_check_at, s.fresh_until,
			       coalesce(s.evaluated_org_id::text, ''), coalesce(s.evaluated_policy_revision, 0),
			       coalesce(s.evaluated_warn_before_seconds, 0), coalesce(s.evaluation_status, '')
			from project_environments e join projects p on p.id=e.project_id
			left join project_environment_backup_alert_schedules s on s.environment_id=e.id
			where p.org_id=$1 and e.protected
			  and ($2::text='' or p.account_id=nullif($2, '')::uuid)
			  and ($3::text[] is null or p.id::text=any($3))
			  and ($4::text[] is null or e.id::text=any($4))
			  and ($5::text='' or e.id>nullif($5, '')::uuid)
			order by e.id limit $6
		`, q.OrganizationID, q.AccountID, q.ProjectIDs, q.EnvironmentIDs, q.AfterEnvironmentID, q.Limit)
		if err != nil {
			return err
		}
		records, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (ProjectEnvironmentBackupCoverageRecord, error) {
			var record ProjectEnvironmentBackupCoverageRecord
			env := &record.Environment
			err := row.Scan(&env.ID, &env.Slug, &env.ProjectID, &env.AccountID, &record.ProjectSlug,
				&env.PromotionBackupMaxAgeSeconds, &env.PromotionBackupPolicyRevision, &env.PromotionBackupWarnBeforeSeconds,
				&record.NextCheckAt, &record.LastAttemptedAt, &record.LastSuccessfulCheckAt, &record.FreshUntil,
				&record.EvaluatedOrgID, &record.EvaluatedRevision, &record.EvaluatedWarnBefore, &record.EvaluationStatus)
			return record, err
		})
		if err != nil {
			return err
		}
		for i := range records {
			record := &records[i]
			err := readProjectEnvironmentBackupSnapshot(ctx, tx, record.Environment.AccountID, record.Environment, true,
				func(_ context.Context, _ sqlc.DBTX, _ ProjectEnvironment, apps []App, _ bool) error {
					record.Workloads = make([]api.ProjectEnvironmentBackupWorkload, 0, len(apps))
					for _, app := range apps {
						record.Workloads = append(record.Workloads, api.ProjectEnvironmentBackupWorkload{WorkloadSlug: app.Slug, AppID: app.ID})
					}
					return nil
				})
			if err != nil {
				return err
			}
		}
		return nil
	})
	return records, mapErr(err)
}
