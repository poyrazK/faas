package state

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type GitHubProductionSmokeTarget struct {
	AccountID, AppID, DeploymentID, Repository, CommitSHA, VerificationAttempt string
	GitHubDeploymentID, RepositoryID, RunID, RunAttempt, JobID                 int64
	Status                                                                     string
}

const productionSmokeEventMatch = `
	where o.deployment_id=d.id and d.id=$1::uuid and a.id=$2::uuid and a.account_id=$3::uuid
	  and a.status<>'deleted' and lower(a.github_repo_full_name)=lower($4)
	  and coalesce(a.github_repo_id, $9)=$9 and a.github_install_id=d.github_installation_id
	  and d.kind='github' and d.scope='default' and d.commit_sha=$5
	  and lower(d.source_url)=lower('github://' || $4 || '@' || $5)
	  and o.production_workflow_github_id=$6 and o.production_workflow_verification_attempt=$7
	  and o.production_workflow_delivered_at is not null
`

func (target GitHubProductionSmokeTarget) queryArgs() []any {
	return []any{target.DeploymentID, target.AppID, target.AccountID, target.Repository, target.CommitSHA, target.GitHubDeploymentID,
		target.VerificationAttempt, target.Status, target.RepositoryID, target.RunID, target.RunAttempt, target.JobID}
}

// GitHubProductionSmokeStatus authorizes a fresh exact-release probe only for
// an attempt already registered by the signed GitHub run.
func (s *PgStore) GitHubProductionSmokeStatus(ctx context.Context, target GitHubProductionSmokeTarget) (string, error) {
	var status string
	err := s.pool.QueryRow(ctx, `
		select s.status from github_check_updates o
		join deployments d on d.id=o.deployment_id
		join apps a on a.id=d.app_id
		join github_production_smoke_attempts s on s.deployment_id=d.id
		`+productionSmokeEventMatch+`
		  and $8::text='passed'
		  and o.production_workflow_repository_id=$9 and o.production_workflow_run_id=$10
		  and s.run_attempt=$11 and s.job_id=$12
	`, target.queryArgs()...).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrConflict
	}
	return status, err
}

// RecordGitHubProductionSmoke binds one GitHub run to its published event.
// Each attempt gets its own receipt, with an idempotent running-to-terminal transition.
func (s *PgStore) RecordGitHubProductionSmoke(ctx context.Context, target GitHubProductionSmokeTarget) error {
	tag, err := s.pool.Exec(ctx, `
		with bound as (
			update github_check_updates o set production_workflow_repository_id=$9, production_workflow_run_id=$10
			from deployments d join apps a on a.id=d.app_id
			`+productionSmokeEventMatch+`
			  and (o.production_workflow_run_id is null
			       or (o.production_workflow_repository_id=$9 and o.production_workflow_run_id=$10))
			  and ($8='running' or exists (
			       select 1 from github_production_smoke_attempts s
			       where s.deployment_id=d.id and s.run_attempt=$11 and s.job_id=$12))
			returning o.deployment_id
		)
		insert into github_production_smoke_attempts as s (deployment_id, status, run_attempt, job_id)
		select deployment_id, $8, $11, $12 from bound
		on conflict (deployment_id, run_attempt) do update
		   set status=case when s.status='running' then excluded.status else s.status end,
		       updated_at=case when s.status='running' and excluded.status<>'running'
		                       then clock_timestamp() else s.updated_at end
		 where s.job_id=excluded.job_id
		   and (s.status='running' or excluded.status='running' or s.status=excluded.status)
	`, target.queryArgs()...)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "github_check_updates_production_workflow_run" {
		return ErrConflict
	}
	if err == nil && tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return err
}
