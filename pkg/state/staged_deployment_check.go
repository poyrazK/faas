package state

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type StagedDeploymentCheckRun struct {
	RunID, Attempt, JobID int64
	PolicyRevision        int64
}

type StagedDeploymentCheckStore interface {
	StagedDeploymentCheckProviderID(context.Context, string, string) (int64, error)
	SaveStagedDeploymentCheckGrant(context.Context, PreviewBrowserGrant, int64, StagedDeploymentCheckRun) error
	HasStagedDeploymentCheckGrant(context.Context, string, StagedDeploymentCheckRun) (bool, error)
}

func (s *PgStore) StagedDeploymentCheckProviderID(ctx context.Context, appID, deploymentID string) (int64, error) {
	id, err := sqlc.New().ReadStagedDeploymentCheckProviderID(ctx, s.pool, sqlc.ReadStagedDeploymentCheckProviderIDParams{
		AppID: mustPgUUID(appID), DeploymentID: mustPgUUID(deploymentID),
	})
	return id, mapErr(err)
}

func (s *PgStore) SaveStagedDeploymentCheckGrant(ctx context.Context, grant PreviewBrowserGrant, githubID int64, run StagedDeploymentCheckRun) error {
	if run.PolicyRevision > 0 {
		tag, err := s.pool.Exec(ctx, `
			WITH target AS (
				SELECT d.id FROM deployments d
				JOIN apps a ON a.id = d.app_id
				JOIN deployment_check_policies p ON p.app_id = a.id
				JOIN github_deployments g ON g.deployment_id = d.id
				WHERE d.id = $1 AND a.id = $2 AND g.github_deployment_id = $3
				  AND d.kind = 'github' AND d.scope = 'default' AND d.status = 'live' AND d.traffic_percent = 0
				  AND d.deleted_at IS NULL AND a.deleted_at IS NULL AND a.preview_of_slug IS NULL
				  AND p.revision = $4
				  AND d.stage_state #> '{staged_github_check,policy,revision}' = to_jsonb(p.revision)
				  AND d.stage_state #> '{staged_github_check,policy,required_checks}' = to_jsonb(p.required_checks)
				  AND NOT EXISTS (
				    SELECT 1 FROM deployments newer
				    WHERE newer.app_id = d.app_id AND newer.scope = d.scope AND newer.deleted_at IS NULL
				      AND (newer.created_at, newer.id) > (d.created_at, d.id)
				  )
				FOR UPDATE OF d
			)
			INSERT INTO staged_deployment_policy_grants (deployment_id, run_id, run_attempt, job_id, token_digest, expires_at)
			SELECT target.id, $5, $6, $7, $8, $9 FROM target
			ON CONFLICT (deployment_id, run_id, run_attempt, job_id) DO UPDATE
			SET token_digest = excluded.token_digest, expires_at = excluded.expires_at`,
			grant.DeploymentID, grant.AppID, githubID, run.PolicyRevision, run.RunID, run.Attempt, run.JobID, grant.TokenDigest, grant.ExpiresAt)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrConflict
		}
		return err
	}
	rows, err := sqlc.New().SaveStagedDeploymentCheckGrant(ctx, s.pool, sqlc.SaveStagedDeploymentCheckGrantParams{
		AppID: mustPgUUID(grant.AppID), DeploymentID: mustPgUUID(grant.DeploymentID), GithubDeploymentID: githubID,
		RunID: run.RunID, RunAttempt: run.Attempt, JobID: run.JobID, TokenDigest: grant.TokenDigest,
		ExpiresAt: pgtype.Timestamptz{Time: grant.ExpiresAt, Valid: true},
	})
	if err == nil && rows == 0 {
		return ErrConflict
	}
	return err
}

func (s *PgStore) HasStagedDeploymentCheckGrant(ctx context.Context, id string, run StagedDeploymentCheckRun) (bool, error) {
	if run.PolicyRevision > 0 {
		var found bool
		err := s.pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM staged_deployment_policy_grants
			WHERE deployment_id = $1 AND run_id = $2 AND run_attempt = $3 AND job_id = $4
		)`, id, run.RunID, run.Attempt, run.JobID).Scan(&found)
		return found, err
	}
	return sqlc.New().HasStagedDeploymentCheckGrant(ctx, s.pool, sqlc.HasStagedDeploymentCheckGrantParams{
		DeploymentID: mustPgUUID(id), RunID: run.RunID, RunAttempt: run.Attempt, JobID: run.JobID,
	})
}
