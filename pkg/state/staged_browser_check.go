package state

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type StagedBrowserCheckTarget struct {
	AppID              string
	Repository         string
	Spec               string
	GitHubDeploymentID int64
	RunAttempt         int64
}

type StagedBrowserCheckStore interface {
	ReadPassedStagedBrowserCheck(context.Context, StagedBrowserCheckTarget, api.PreviewBrowserCheck) (api.PreviewBrowserCheck, error)
	RecordStagedBrowserCheck(context.Context, StagedBrowserCheckTarget, api.PreviewBrowserCheck, PreviewBrowserGrant) (api.PreviewBrowserCheck, error)
}

const stagedBrowserCheckTargetSQL = `
	from deployments d
	join github_deployments g on g.deployment_id = d.id
	join apps a on a.id = d.app_id
	where d.id = $1::uuid and d.app_id = $2::uuid and g.github_deployment_id = $3
	  and d.kind = 'github' and d.scope = 'default' and d.commit_sha = $4
	  and lower(d.source_url) = lower('github://' || $5 || '@' || $4)
	  and d.deleted_at is null and a.deleted_at is null and a.preview_of_slug is null
	  and d.stage_state->>'staged_browser_check_spec' = $6
	  and coalesce(d.stage_state->>'staged_response_path', '') <> ''`

// ReadPassedStagedBrowserCheck retrieves proof for the original workflow
// even after the deployment stops being eligible for a browser grant.
func (s *PgStore) ReadPassedStagedBrowserCheck(ctx context.Context, target StagedBrowserCheckTarget, check api.PreviewBrowserCheck) (api.PreviewBrowserCheck, error) {
	return readPassedStagedBrowserCheck(ctx, s.pool, target, check)
}

func readPassedStagedBrowserCheck(ctx context.Context, db sqlc.DBTX, target StagedBrowserCheckTarget, check api.PreviewBrowserCheck) (api.PreviewBrowserCheck, error) {
	var prior api.PreviewBrowserCheck
	err := db.QueryRow(ctx, `select d.stage_state->'staged_browser_check'`+stagedBrowserCheckTargetSQL+`
	  and exists (
	    select 1 from deployment_browser_checks b
	    where b.deployment_id = d.id and b.workflow_run_id = $7 and b.run_attempt <= $8
	      and b.outcome = 'passed' and b.response_observed
	  )`, check.DeploymentID, target.AppID, target.GitHubDeploymentID, check.CommitSHA, target.Repository,
		target.Spec, check.WorkflowRunID, target.RunAttempt).Scan(&prior)
	if err != nil {
		return api.PreviewBrowserCheck{}, mapErr(err)
	}
	if !prior.PassedFor(check.CommitSHA, check.DeploymentID) || prior.WorkflowRunID != check.WorkflowRunID {
		return api.PreviewBrowserCheck{}, ErrConflict
	}
	return prior, nil
}

// RecordStagedBrowserCheck serializes a grant or receipt with traffic changes.
func (s *PgStore) RecordStagedBrowserCheck(ctx context.Context, target StagedBrowserCheckTarget, check api.PreviewBrowserCheck, grant PreviewBrowserGrant) (api.PreviewBrowserCheck, error) {
	raw, err := json.Marshal(check)
	if err != nil {
		return api.PreviewBrowserCheck{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return api.PreviewBrowserCheck{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var id string
	var eligible bool
	err = tx.QueryRow(ctx, `
		select d.id::text, d.status = 'live' and d.traffic_percent = 0
		  and exists (
		    select 1 from deployments prev
		    where prev.id::text = d.stage_state->>'staged_predecessor_deployment_id'
		      and prev.app_id = d.app_id and prev.scope = d.scope
		      and prev.deleted_at is null and prev.status = 'live' and prev.traffic_percent = 100
		  )
		  and not exists (
		    select 1 from deployments newer
		    where newer.app_id = d.app_id and newer.scope = d.scope
		      and (newer.created_at, newer.id) > (d.created_at, d.id)
		  )
		`+stagedBrowserCheckTargetSQL+` for update of d`, check.DeploymentID, target.AppID, target.GitHubDeploymentID,
		check.CommitSHA, target.Repository, target.Spec).Scan(&id, &eligible)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.PreviewBrowserCheck{}, ErrConflict
	}
	if err != nil {
		return api.PreviewBrowserCheck{}, err
	}

	if check.Outcome == api.PreviewBrowserCheckRunning {
		// Completion or promotion may have raced with the handler's read.
		if prior, err := readPassedStagedBrowserCheck(ctx, tx, target, check); !errors.Is(err, ErrNotFound) {
			return prior, err
		}
	}
	if !eligible {
		return api.PreviewBrowserCheck{}, ErrConflict
	}

	if check.Outcome == api.PreviewBrowserCheckRunning {
		tag, err := tx.Exec(ctx, `
			insert into deployment_browser_checks
			  (deployment_id, workflow_run_id, run_attempt, outcome, token_digest, expires_at, updated_at)
			values ($1::uuid, $2, $3, 'running', $4, $5, $6)
			on conflict (deployment_id) do update
			set run_attempt = excluded.run_attempt, outcome = 'running', first_failure = '',
			    response_observed = false, token_digest = excluded.token_digest,
			    expires_at = excluded.expires_at, updated_at = excluded.updated_at
			where deployment_browser_checks.workflow_run_id = excluded.workflow_run_id
			  and deployment_browser_checks.outcome <> 'passed'
			  and (deployment_browser_checks.run_attempt < excluded.run_attempt or
			       (deployment_browser_checks.run_attempt = excluded.run_attempt and deployment_browser_checks.outcome = 'running'))`,
			id, check.WorkflowRunID, target.RunAttempt, grant.TokenDigest, grant.ExpiresAt, check.UpdatedAt)
		if err != nil {
			return api.PreviewBrowserCheck{}, err
		}
		if tag.RowsAffected() != 1 {
			return api.PreviewBrowserCheck{}, ErrConflict
		}
	} else {
		tag, err := tx.Exec(ctx, `
			update deployment_browser_checks
			set outcome = $4, first_failure = $5, updated_at = $6, response_observed = $7
			where deployment_id = $1::uuid and workflow_run_id = $2 and run_attempt = $3 and outcome = 'running'`,
			id, check.WorkflowRunID, target.RunAttempt, check.Outcome, check.FirstFailure, check.UpdatedAt,
			check.ObservedDeployment == id)
		if err != nil {
			return api.PreviewBrowserCheck{}, err
		}
		if tag.RowsAffected() != 1 {
			return api.PreviewBrowserCheck{}, ErrConflict
		}
	}

	if _, err := tx.Exec(ctx, `
		with recorded as (
		  update deployments
		  set stage_state = jsonb_set(stage_state, '{staged_browser_check}', $2::jsonb)
		  where id = $1::uuid returning id as deployment_id
		)`+enqueuePreviewBrowserCheck, id, raw); err != nil {
		return api.PreviewBrowserCheck{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return api.PreviewBrowserCheck{}, err
	}
	return check, nil
}
