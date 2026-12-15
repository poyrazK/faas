package state

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

type PreviewBrowserCheckTarget struct {
	PRPreviewSet
	GitHubDeploymentID int64
	RunAttempt         int64
}

type PreviewBrowserCheckStore interface {
	BeginPreviewBrowserCheck(context.Context, PreviewBrowserCheckTarget, api.PreviewBrowserCheck, PreviewBrowserGrant) error
	FinishPreviewBrowserCheck(context.Context, PreviewBrowserCheckTarget, api.PreviewBrowserCheck) error
	PreviewBrowserCheck(context.Context, string) (*api.PreviewBrowserCheck, error)
}

// Recheck the GitHub deployment mapping and exact release in the write itself.
// The current head is independent of the live status of the previous release.
const currentBrowserCheckTarget = `
	from pr_preview_sets p
	join apps a on a.id = p.root_app_id
	join lateral (
	  select id, status from deployments
	  where app_id = p.root_app_id and kind = 'preview' and commit_sha = p.commit_sha
	    and deleted_at is null
	  order by created_at desc, id desc limit 1
	) latest on true
	join github_deployments g on g.deployment_id = latest.id
	where p.installation_id = $1 and p.repo_full_name = $2 and p.pr_number = $3
	  and p.root_app_id = $4::uuid and latest.id = $5::uuid and g.github_deployment_id = $6
	  and p.commit_sha = $7 and p.closed_at is null and p.setup_error is null
	  and p.branch_fallback is null and p.member_app_ids = array[$4::uuid::text]
	  and (p.member_pins_head is distinct from p.commit_sha
	       or coalesce(p.member_pins ->> ($4::uuid::text), p.commit_sha) = p.commit_sha)
	  and latest.status = 'live' and a.deleted_at is null and a.preview_pr_state = 'open'
	  and (a.preview_expires_at is null or a.preview_expires_at > now())`

const enqueuePreviewBrowserCheck = `
		insert into github_check_updates (deployment_id)
		select deployment_id from recorded
		on conflict (deployment_id) do update
		  set generation = github_check_updates.generation + 1, status = 'pending', attempts = 0,
		      next_attempt_at = now(), last_error = '', processed_at = null, updated_at = now()`

func (s *PgStore) BeginPreviewBrowserCheck(ctx context.Context, target PreviewBrowserCheckTarget, check api.PreviewBrowserCheck, grant PreviewBrowserGrant) error {
	tag, err := s.pool.Exec(ctx, `
		with recorded as (
		insert into deployment_browser_checks
		  (deployment_id, workflow_run_id, run_attempt, outcome, token_digest, expires_at, updated_at)
		select latest.id, $8, $9, 'running', $10, $11, $12
		`+currentBrowserCheckTarget+`
		on conflict (deployment_id) do update
		set run_attempt = excluded.run_attempt, outcome = 'running', first_failure = '', response_observed = false,
		    token_digest = excluded.token_digest, expires_at = excluded.expires_at, updated_at = excluded.updated_at
		where deployment_browser_checks.workflow_run_id = excluded.workflow_run_id
		  and (deployment_browser_checks.run_attempt < excluded.run_attempt
		    or (deployment_browser_checks.run_attempt = excluded.run_attempt and deployment_browser_checks.outcome = 'running'))
		returning deployment_id
		)`+enqueuePreviewBrowserCheck,
		target.InstallationID, target.RepoFullName, target.PRNumber, target.RootAppID, check.DeploymentID,
		target.GitHubDeploymentID, check.CommitSHA, check.WorkflowRunID, target.RunAttempt,
		grant.TokenDigest, grant.ExpiresAt, check.UpdatedAt)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return err
}

func (s *PgStore) FinishPreviewBrowserCheck(ctx context.Context, target PreviewBrowserCheckTarget, check api.PreviewBrowserCheck) error {
	tag, err := s.pool.Exec(ctx, `
		with current_release as (
		  select latest.id `+currentBrowserCheckTarget+`
		), recorded as (
		  update deployment_browser_checks b
		  set outcome = $10, first_failure = $11, updated_at = $12, response_observed = $13
		  from current_release c
		  where b.deployment_id = c.id and b.workflow_run_id = $8 and b.run_attempt = $9 and b.outcome = 'running'
		  returning b.deployment_id
		)`+enqueuePreviewBrowserCheck,
		target.InstallationID, target.RepoFullName, target.PRNumber, target.RootAppID, check.DeploymentID,
		target.GitHubDeploymentID, check.CommitSHA, check.WorkflowRunID, target.RunAttempt,
		check.Outcome, check.FirstFailure, check.UpdatedAt, check.ObservedDeployment == check.DeploymentID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return err
}

func (s *PgStore) PreviewBrowserCheck(ctx context.Context, deploymentID string) (*api.PreviewBrowserCheck, error) {
	check := api.PreviewBrowserCheck{DeploymentID: deploymentID}
	var observed bool
	err := s.pool.QueryRow(ctx, `
		select d.commit_sha, b.outcome, b.workflow_run_id, b.first_failure, b.updated_at, b.response_observed
		from deployment_browser_checks b join deployments d on d.id = b.deployment_id
		where b.deployment_id = $1::uuid`, deploymentID).
		Scan(&check.CommitSHA, &check.Outcome, &check.WorkflowRunID, &check.FirstFailure, &check.UpdatedAt, &observed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if observed {
		check.ObservedDeployment = deploymentID
	}
	return &check, nil
}
